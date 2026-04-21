package smtpd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/google/uuid"

	"github.com/kurotch321/smtp-oauth-gateway/internal/alias"
	"github.com/kurotch321/smtp-oauth-gateway/internal/audit"
	"github.com/kurotch321/smtp-oauth-gateway/internal/mailqueue"
	"github.com/kurotch321/smtp-oauth-gateway/internal/users"
)

// Metrics counters the backend updates. Keep zero-value useful for tests.
type Metrics struct {
	AuthOK        func()
	AuthFailed    func()
	MessageQueued func()
	MessageReject func(reason string)
}

func (m Metrics) authOK()              { if m.AuthOK != nil { m.AuthOK() } }
func (m Metrics) authFail()            { if m.AuthFailed != nil { m.AuthFailed() } }
func (m Metrics) queued()              { if m.MessageQueued != nil { m.MessageQueued() } }
func (m Metrics) reject(reason string) { if m.MessageReject != nil { m.MessageReject(reason) } }

// Options configure the SMTP backend.
type Options struct {
	Users          *users.Store
	Queue          *mailqueue.Queue
	Audit          *audit.Logger
	Alias          *alias.Resolver
	MaxMessageSize int64
	RatePerMin     int
	AuthMinLatency time.Duration
	OverrideFrom   bool
	Metrics        Metrics
}

// Backend is the emersion/go-smtp backend. Created once.
type Backend struct {
	opts  Options
	rl    *perUserRateLimiter
	log   *slog.Logger
}

func NewBackend(opts Options, log *slog.Logger) *Backend {
	return &Backend{
		opts: opts,
		rl:   newRateLimiter(opts.RatePerMin),
		log:  log,
	}
}

func (b *Backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	return &session{b: b, conn: c}, nil
}

// session is per-SMTP-connection state.
type session struct {
	b    *Backend
	conn *smtp.Conn

	user     *users.User
	from     string
	rewrite  bool
	rcpts    []string
}

func (s *session) Reset() {
	s.from = ""
	s.rewrite = false
	s.rcpts = nil
}

func (s *session) Logout() error { return nil }

// AuthMechanisms advertises PLAIN and LOGIN, gated by TLS.
func (s *session) AuthMechanisms() []string {
	if !s.tlsActive() {
		return nil
	}
	return []string{sasl.Plain, sasl.Login}
}

// Auth returns the requested SASL server, performing the verification inside.
func (s *session) Auth(mech string) (sasl.Server, error) {
	if !s.tlsActive() {
		return nil, &smtp.SMTPError{Code: 538, EnhancedCode: smtp.EnhancedCode{5, 7, 11}, Message: "STARTTLS required before AUTH"}
	}
	switch mech {
	case sasl.Plain:
		return sasl.NewPlainServer(func(identity, username, password string) error {
			return s.doAuth(username, password)
		}), nil
	case sasl.Login:
		return newLoginServer(func(username, password string) error {
			return s.doAuth(username, password)
		}), nil
	}
	return nil, fmt.Errorf("unsupported mechanism %q", mech)
}

func (s *session) tlsActive() bool {
	if s.conn == nil {
		return true // assume for tests
	}
	st, ok := s.conn.TLSConnectionState()
	_ = st
	return ok
}

func (s *session) doAuth(username, password string) error {
	start := time.Now()
	defer s.padLatency(start)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u, err := s.b.opts.Users.Authenticate(ctx, username, password)
	if err != nil {
		s.b.opts.Metrics.authFail()
		if s.b.opts.Audit != nil {
			s.b.opts.Audit.Write(ctx, audit.Entry{
				Actor:  audit.ActorSMTP,
				Action: audit.ActionSMTPAuthFail,
				Target: username,
				Details: map[string]any{
					"remote": s.remoteAddr(),
					"reason": errReason(err),
				},
			})
		}
		return &smtp.SMTPError{Code: 535, EnhancedCode: smtp.EnhancedCode{5, 7, 8}, Message: "authentication failed"}
	}
	s.user = u
	s.b.opts.Metrics.authOK()
	if s.b.opts.Audit != nil {
		s.b.opts.Audit.Write(ctx, audit.Entry{
			Actor: audit.ActorSMTP, Action: audit.ActionSMTPAuthOK, Target: u.Username,
			Details: map[string]any{"remote": s.remoteAddr()},
		})
	}
	return nil
}

// padLatency ensures every auth attempt takes at least AuthMinLatency to
// mitigate timing oracles between user-not-found and wrong-password.
func (s *session) padLatency(start time.Time) {
	min := s.b.opts.AuthMinLatency
	if min <= 0 {
		return
	}
	elapsed := time.Since(start)
	if elapsed < min {
		time.Sleep(min - elapsed)
	}
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	if s.user == nil {
		return errAuthRequired()
	}
	if !s.b.rl.allow(s.user.Username) {
		s.b.opts.Metrics.reject("rate_limit")
		return &smtp.SMTPError{Code: 452, EnhancedCode: smtp.EnhancedCode{4, 7, 1}, Message: "rate limit exceeded, try again later"}
	}
	decided, rewritten, err := s.b.opts.Alias.Decide(s.user, strings.TrimSpace(from))
	if err != nil {
		s.b.opts.Metrics.reject("alias_policy")
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "alias policy rejected sender"}
	}
	if rewritten && !s.b.opts.OverrideFrom {
		s.b.opts.Metrics.reject("from_mismatch")
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "From address not permitted for this user"}
	}
	s.from = decided
	s.rewrite = rewritten
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	if s.user == nil {
		return errAuthRequired()
	}
	to = strings.TrimSpace(to)
	if _, err := mail.ParseAddress(to); err != nil {
		return &smtp.SMTPError{Code: 501, Message: "bad recipient address"}
	}
	if len(s.rcpts) >= 100 {
		return &smtp.SMTPError{Code: 452, Message: "too many recipients"}
	}
	s.rcpts = append(s.rcpts, to)
	return nil
}

func (s *session) Data(r io.Reader) error {
	if s.user == nil {
		return errAuthRequired()
	}
	if s.from == "" {
		return &smtp.SMTPError{Code: 503, Message: "need MAIL before DATA"}
	}
	if len(s.rcpts) == 0 {
		return &smtp.SMTPError{Code: 503, Message: "need RCPT before DATA"}
	}

	max := s.b.opts.MaxMessageSize
	if max <= 0 {
		max = 25 * 1024 * 1024
	}
	limited := &io.LimitedReader{R: r, N: max + 1}
	buf, err := io.ReadAll(limited)
	if err != nil {
		return &smtp.SMTPError{Code: 451, Message: "read error"}
	}
	if int64(len(buf)) > max {
		s.b.opts.Metrics.reject("size")
		return &smtp.SMTPError{Code: 552, EnhancedCode: smtp.EnhancedCode{5, 3, 4}, Message: "message exceeds size limit"}
	}

	rewritten := ensureFromHeader(buf, s.from)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	uid := s.user.ID
	msg := mailqueue.Message{
		UserID:     ptrUUID(uid),
		FromAddr:   s.from,
		ToAddrs:    append([]string(nil), s.rcpts...),
		RawMessage: rewritten,
	}
	qid, err := s.b.opts.Queue.Enqueue(ctx, msg)
	if err != nil {
		s.b.log.Error("enqueue failed", "err", err, "user", s.user.Username)
		return &smtp.SMTPError{Code: 451, Message: "temporary failure queuing message"}
	}
	_ = s.b.opts.Users.MarkUsed(ctx, uid)

	s.b.opts.Metrics.queued()
	if s.b.opts.Audit != nil {
		details := map[string]any{
			"queue_id":   qid.String(),
			"from":       s.from,
			"to":         s.rcpts,
			"bytes":      len(rewritten),
			"rewritten":  s.rewrite,
			"alias_mode": string(s.user.AliasMode),
		}
		action := audit.ActionMailSent
		if s.rewrite {
			action = audit.ActionMailRewritten
		}
		s.b.opts.Audit.Write(ctx, audit.Entry{
			Actor: audit.ActorSMTP, Action: action, Target: s.user.Username, Details: details,
		})
	}

	s.Reset()
	return nil
}

// ensureFromHeader replaces or inserts a From: header that matches `from`.
// The body is returned unmodified if the existing From header already matches.
func ensureFromHeader(raw []byte, from string) []byte {
	headerEnd := findHeaderEnd(raw)
	if headerEnd < 0 {
		// No body separator; prepend header to whole payload.
		return append([]byte("From: "+from+"\r\n\r\n"), raw...)
	}
	head := raw[:headerEnd]
	rest := raw[headerEnd:]

	idx := indexHeader(head, "From:")
	if idx < 0 {
		// Insert new header at the top.
		newHead := append([]byte("From: "+from+"\r\n"), head...)
		return append(newHead, rest...)
	}
	// Replace existing value on the matched logical line.
	lineEnd := idx
	for lineEnd < len(head) {
		nl := bytesIndexByte(head[lineEnd:], '\n')
		if nl < 0 {
			lineEnd = len(head)
			break
		}
		lineEnd += nl + 1
		// Continuation?
		if lineEnd < len(head) && (head[lineEnd] == ' ' || head[lineEnd] == '\t') {
			continue
		}
		break
	}
	newHead := make([]byte, 0, len(head)+len(from))
	newHead = append(newHead, head[:idx]...)
	newHead = append(newHead, []byte("From: "+from+"\r\n")...)
	newHead = append(newHead, head[lineEnd:]...)
	return append(newHead, rest...)
}

func findHeaderEnd(raw []byte) int {
	// Look for CRLFCRLF or LFLF
	if i := bytesIndex(raw, []byte("\r\n\r\n")); i >= 0 {
		return i + 2 // point at the blank line's CRLF start (keeps header section)
	}
	if i := bytesIndex(raw, []byte("\n\n")); i >= 0 {
		return i + 1
	}
	return -1
}

// indexHeader finds the start of a header line whose name (case-insensitive) matches prefix ("From:" etc).
func indexHeader(head []byte, prefix string) int {
	lower := toLower(prefix)
	i := 0
	for i < len(head) {
		if hasPrefixLower(head[i:], lower) {
			return i
		}
		nl := bytesIndexByte(head[i:], '\n')
		if nl < 0 {
			return -1
		}
		i += nl + 1
	}
	return -1
}

func hasPrefixLower(s []byte, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func bytesIndex(haystack, needle []byte) int {
	if len(needle) == 0 {
		return 0
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func bytesIndexByte(s []byte, c byte) int {
	for i, b := range s {
		if b == c {
			return i
		}
	}
	return -1
}

func ptrUUID(u uuid.UUID) *uuid.UUID { return &u }

func errAuthRequired() error {
	return &smtp.SMTPError{Code: 530, EnhancedCode: smtp.EnhancedCode{5, 7, 0}, Message: "authentication required"}
}

func (s *session) remoteAddr() string {
	if s.conn == nil {
		return ""
	}
	return s.conn.Conn().RemoteAddr().String()
}

// Server constructs an *smtp.Server wired to the given backend with sensible
// defaults. tlsConfig may be nil for plaintext test environments.
func Server(backend *Backend, addr string, tlsConfig *tls.Config, cfg ServerConfig) *smtp.Server {
	s := smtp.NewServer(backend)
	s.Addr = addr
	s.Domain = cfg.Domain
	s.MaxMessageBytes = cfg.MaxMessageSize
	s.MaxRecipients = 100
	s.ReadTimeout = cfg.ReadTimeout
	s.WriteTimeout = cfg.WriteTimeout
	s.AllowInsecureAuth = false
	if tlsConfig != nil {
		s.TLSConfig = tlsConfig
	}
	s.EnableSMTPUTF8 = true
	s.EnableBINARYMIME = false
	return s
}

// ServerConfig is the subset of config the smtpd package consumes.
type ServerConfig struct {
	Domain         string
	MaxMessageSize int64
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
}

func errReason(err error) string {
	switch {
	case errors.Is(err, users.ErrNotFound):
		return "user_not_found"
	case errors.Is(err, users.ErrDisabled):
		return "user_disabled"
	case errors.Is(err, users.ErrBadPassword):
		return "bad_password"
	}
	return "error"
}
