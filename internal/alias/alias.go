package alias

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kurotch321/smtp-oauth-gateway/internal/users"
)

// Resolver decides the actual From address for outgoing mail based on the
// gateway user's alias policy and the shared mailbox primary address.
type Resolver struct {
	SharedMailbox string // e.g. "homelab@example.ne.jp"
}

func NewResolver(sharedMailbox string) (*Resolver, error) {
	if !strings.Contains(sharedMailbox, "@") {
		return nil, fmt.Errorf("shared mailbox must be a full email, got %q", sharedMailbox)
	}
	return &Resolver{SharedMailbox: sharedMailbox}, nil
}

// Decide returns the address to put on MAIL FROM / From: for this user.
// requestedFrom is what the SMTP client supplied (may be empty). It is used
// solely to report a mismatch, not to override the policy.
//
// The returned rewritten flag is true when the gateway changed the address.
func (r *Resolver) Decide(u *users.User, requestedFrom string) (addr string, rewritten bool, err error) {
	expected, err := r.Expected(u)
	if err != nil {
		return "", false, err
	}
	if requestedFrom == "" {
		return expected, false, nil
	}
	if strings.EqualFold(strings.TrimSpace(requestedFrom), expected) {
		return expected, false, nil
	}
	return expected, true, nil
}

// Expected computes the canonical From address for the user without considering
// the client-supplied value.
func (r *Resolver) Expected(u *users.User) (string, error) {
	switch u.AliasMode {
	case users.AliasNone:
		return r.SharedMailbox, nil
	case users.AliasPlus:
		label := strings.TrimSpace(u.AliasValue)
		if label == "" {
			return "", errors.New("plus alias requires alias_value")
		}
		local, domain, ok := splitAddr(r.SharedMailbox)
		if !ok {
			return "", fmt.Errorf("invalid shared mailbox %q", r.SharedMailbox)
		}
		return fmt.Sprintf("%s+%s@%s", local, label, domain), nil
	case users.AliasFull:
		v := strings.TrimSpace(u.AliasValue)
		if v == "" || !strings.Contains(v, "@") {
			return "", errors.New("full alias requires a complete address in alias_value")
		}
		return v, nil
	}
	return "", fmt.Errorf("unknown alias_mode %q", u.AliasMode)
}

func splitAddr(addr string) (local, domain string, ok bool) {
	i := strings.LastIndex(addr, "@")
	if i <= 0 || i == len(addr)-1 {
		return "", "", false
	}
	return addr[:i], addr[i+1:], true
}
