package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/kurotch321/smtp-oauth-gateway/internal/audit"
	"github.com/kurotch321/smtp-oauth-gateway/internal/users"
)

// HealthChecker is implemented by components that expose a Ping-style health
// probe (e.g. the Graph client).
type HealthChecker interface {
	Ping(ctx context.Context) error
}

// Options configure the admin web handlers.
type Options struct {
	Users         *users.Store
	Audit         *audit.Logger
	Graph         HealthChecker
	DB            HealthChecker
	SessionSecret string
	SessionMaxAge time.Duration
	CookieSecure  bool
	OIDC          OIDCOptions
	Logger        *slog.Logger
}

type OIDCOptions struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	AdminRole    string
}

// Server registers admin handlers on a fresh *http.ServeMux.
type Server struct {
	opts   Options
	signer *cookieSigner
	oidc   *oidcBundle
	log    *slog.Logger
}

// New constructs an admin Server. OIDC discovery is performed here so failures
// surface at startup rather than on first login.
func New(ctx context.Context, opts Options) (*Server, error) {
	if opts.SessionSecret == "" {
		return nil, errors.New("admin: session secret is required")
	}
	bundle, err := newOIDC(ctx, oidcConfig{
		IssuerURL:    opts.OIDC.IssuerURL,
		ClientID:     opts.OIDC.ClientID,
		ClientSecret: opts.OIDC.ClientSecret,
		RedirectURL:  opts.OIDC.RedirectURL,
		Scopes:       opts.OIDC.Scopes,
		AdminRole:    opts.OIDC.AdminRole,
	})
	if err != nil {
		return nil, err
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Server{
		opts:   opts,
		signer: newCookieSigner(opts.SessionSecret),
		oidc:   bundle,
		log:    log,
	}, nil
}

// Handler returns the admin http.Handler mounted at /admin/* and /oidc/*.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/", s.redirectRoot)
	mux.HandleFunc("GET /admin", s.redirectRoot)

	mux.HandleFunc("GET /admin/login", s.getLogin)
	mux.HandleFunc("POST /admin/login", s.postLogin)
	mux.HandleFunc("GET /oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /admin/logout", s.logout)

	mux.HandleFunc("GET /admin/users", s.requireAuth(s.getUsers))
	mux.HandleFunc("GET /admin/users/new", s.requireAuth(s.getUserNew))
	mux.HandleFunc("POST /admin/users/new", s.requireAuth(s.postUserNew))
	mux.HandleFunc("GET /admin/users/{id}", s.requireAuth(s.getUserEdit))
	mux.HandleFunc("POST /admin/users/{id}", s.requireAuth(s.postUserEdit))
	mux.HandleFunc("POST /admin/users/{id}/delete", s.requireAuth(s.postUserDelete))
	mux.HandleFunc("POST /admin/users/{id}/reset", s.requireAuth(s.postUserReset))

	mux.HandleFunc("GET /admin/audit", s.requireAuth(s.getAudit))
	mux.HandleFunc("GET /admin/health", s.requireAuth(s.getHealth))

	return mux
}

func (s *Server) redirectRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

// --- Auth flow ------------------------------------------------------------

type loginView struct {
	Title, Flash, Error, User, CSRF string
}

func (s *Server) getLogin(w http.ResponseWriter, r *http.Request) {
	s.render(w, tplLogin, loginView{Title: "Sign in", CSRF: s.csrf(w)})
}

func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) {
	if err := s.checkCSRF(r); err != nil {
		http.Error(w, "bad csrf", http.StatusBadRequest)
		return
	}
	// Generate PKCE verifier and state nonce.
	verifier := randomToken(32)
	state := randomToken(24)
	nonce := randomToken(16)
	payload := oauthState{State: state, PKCEVerifier: verifier, Nonce: nonce, CreatedAt: time.Now()}
	tok, err := s.signer.encode(payload)
	if err != nil {
		http.Error(w, "oauth state", http.StatusInternalServerError)
		return
	}
	setCookie(w, oauthCookie, tok, oauthTTL, s.opts.CookieSecure)
	authURL := s.oidc.oauth.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", pkceChallenge(verifier)),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
		oidcNonceParam(nonce),
	)
	http.Redirect(w, r, authURL, http.StatusSeeOther)
}

func oidcNonceParam(n string) oauth2.AuthCodeOption {
	return oauth2.SetAuthURLParam("nonce", n)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if errMsg := r.URL.Query().Get("error"); errMsg != "" {
		http.Error(w, "idp error: "+errMsg, http.StatusUnauthorized)
		return
	}
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		http.Error(w, "missing code/state", http.StatusBadRequest)
		return
	}
	oc, err := r.Cookie(oauthCookie)
	if err != nil {
		http.Error(w, "missing oauth cookie", http.StatusBadRequest)
		return
	}
	var saved oauthState
	if err := s.signer.decode(oc.Value, &saved); err != nil {
		http.Error(w, "bad oauth cookie", http.StatusBadRequest)
		return
	}
	if saved.State != state {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	clearCookie(w, oauthCookie, s.opts.CookieSecure)

	ctx := r.Context()
	tok, err := s.oidc.oauth.Exchange(ctx, code,
		oauth2.SetAuthURLParam("code_verifier", saved.PKCEVerifier))
	if err != nil {
		s.log.Warn("token exchange failed", "err", err)
		http.Error(w, "token exchange failed", http.StatusUnauthorized)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		http.Error(w, "no id_token", http.StatusUnauthorized)
		return
	}
	idToken, err := s.oidc.verifier.Verify(ctx, rawID)
	if err != nil {
		s.log.Warn("id_token verify failed", "err", err)
		http.Error(w, "id_token verify failed", http.StatusUnauthorized)
		return
	}
	var claims claimsSet
	if err := idToken.Claims(&claims); err != nil {
		http.Error(w, "claims parse failed", http.StatusInternalServerError)
		return
	}
	if idToken.Nonce != saved.Nonce {
		http.Error(w, "nonce mismatch", http.StatusUnauthorized)
		return
	}
	if !claims.HasAdminRole(s.oidc.adminRole) {
		s.log.Info("access denied: missing admin role", "sub", claims.Sub, "role", s.oidc.adminRole)
		http.Error(w, "access denied: missing admin role", http.StatusForbidden)
		return
	}

	sp := sessionPayload{
		Sub:       claims.Sub,
		Name:      firstNonEmpty(claims.PreferredUsername, claims.Name, claims.Email, claims.Sub),
		Email:     claims.Email,
		ExpiresAt: time.Now().Add(s.opts.SessionMaxAge),
		Nonce:     randomToken(8),
	}
	cookieVal, err := s.signer.encode(sp)
	if err != nil {
		http.Error(w, "session encode failed", http.StatusInternalServerError)
		return
	}
	setCookie(w, sessionCookie, cookieVal, s.opts.SessionMaxAge, s.opts.CookieSecure)
	s.opts.Audit.Write(ctx, audit.Entry{
		Actor: sp.Name, Action: audit.ActionAdminLogin,
		Details: map[string]any{"sub": sp.Sub, "email": sp.Email},
	})
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	clearCookie(w, sessionCookie, s.opts.CookieSecure)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

type contextKey int

const ctxSession contextKey = 1

func sessionFromCtx(ctx context.Context) *sessionPayload {
	sp, _ := ctx.Value(ctxSession).(*sessionPayload)
	return sp
}

func (s *Server) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		var sp sessionPayload
		if err := s.signer.decode(c.Value, &sp); err != nil || time.Now().After(sp.ExpiresAt) {
			clearCookie(w, sessionCookie, s.opts.CookieSecure)
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		ctx := context.WithValue(r.Context(), ctxSession, &sp)
		h(w, r.WithContext(ctx))
	}
}

// --- CSRF -----------------------------------------------------------------

const csrfCookie = "sog_csrf"

func (s *Server) csrf(w http.ResponseWriter) string {
	t := randomToken(16)
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookie,
		Value:    t,
		Path:     "/",
		HttpOnly: false,
		Secure:   s.opts.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	return t
}

func (s *Server) checkCSRF(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	c, err := r.Cookie(csrfCookie)
	if err != nil {
		return err
	}
	if subtleEqual(c.Value, r.Form.Get("csrf")) && c.Value != "" {
		return nil
	}
	return errors.New("csrf mismatch")
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// --- User CRUD ------------------------------------------------------------

type usersListView struct {
	Title, Flash, Error, User, CSRF string
	Users                           []users.User
}

func (s *Server) getUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.opts.Users.List(r.Context())
	view := usersListView{Title: "Users", User: sessionFromCtx(r.Context()).Name, CSRF: s.csrf(w), Users: list}
	if err != nil {
		view.Error = err.Error()
	}
	s.render(w, tplUsersList, view)
}

type userFormView struct {
	Title, Flash, Error, User, CSRF string
	IsNew                           bool
	Action                          string
	Form                            struct {
		ID         string
		Username   string
		AliasMode  string
		AliasValue string
		Enabled    bool
	}
	GeneratedPW string
	NewPassword string
}

func (s *Server) getUserNew(w http.ResponseWriter, r *http.Request) {
	v := userFormView{
		Title:  "New user",
		User:   sessionFromCtx(r.Context()).Name,
		CSRF:   s.csrf(w),
		IsNew:  true,
		Action: "/admin/users/new",
	}
	v.Form.AliasMode = "none"
	v.Form.Enabled = true
	v.GeneratedPW = generatePassword()
	s.render(w, tplUserForm, v)
}

func (s *Server) postUserNew(w http.ResponseWriter, r *http.Request) {
	if err := s.checkCSRF(r); err != nil {
		http.Error(w, "bad csrf", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.Form.Get("username"))
	password := strings.TrimSpace(r.Form.Get("password"))
	mode, err := users.ParseAliasMode(r.Form.Get("alias_mode"))
	if err != nil {
		s.renderUserFormError(w, r, true, "/admin/users/new", username, r.Form.Get("alias_mode"), r.Form.Get("alias_value"), r.Form.Get("enabled") == "on", password, err.Error())
		return
	}
	aliasVal := strings.TrimSpace(r.Form.Get("alias_value"))
	enabled := r.Form.Get("enabled") == "on"

	u, err := s.opts.Users.Create(r.Context(), username, password, mode, aliasVal, enabled)
	if err != nil {
		s.renderUserFormError(w, r, true, "/admin/users/new", username, string(mode), aliasVal, enabled, password, err.Error())
		return
	}
	sp := sessionFromCtx(r.Context())
	s.opts.Audit.Write(r.Context(), audit.Entry{
		Actor: sp.Name, Action: audit.ActionUserCreate, Target: u.Username,
		Details: map[string]any{"id": u.ID.String(), "alias_mode": string(u.AliasMode), "alias_value": u.AliasValue, "enabled": u.Enabled},
	})
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) getUserEdit(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	u, err := s.opts.Users.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	v := userFormView{
		Title:  "Edit " + u.Username,
		User:   sessionFromCtx(r.Context()).Name,
		CSRF:   s.csrf(w),
		IsNew:  false,
		Action: fmt.Sprintf("/admin/users/%s", u.ID),
	}
	v.Form.ID = u.ID.String()
	v.Form.Username = u.Username
	v.Form.AliasMode = string(u.AliasMode)
	v.Form.AliasValue = u.AliasValue
	v.Form.Enabled = u.Enabled
	s.render(w, tplUserForm, v)
}

func (s *Server) postUserEdit(w http.ResponseWriter, r *http.Request) {
	if err := s.checkCSRF(r); err != nil {
		http.Error(w, "bad csrf", http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	mode, err := users.ParseAliasMode(r.Form.Get("alias_mode"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	enabled := r.Form.Get("enabled") == "on"
	u, err := s.opts.Users.Update(r.Context(), id, mode, strings.TrimSpace(r.Form.Get("alias_value")), enabled)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sp := sessionFromCtx(r.Context())
	s.opts.Audit.Write(r.Context(), audit.Entry{
		Actor: sp.Name, Action: audit.ActionUserUpdate, Target: u.Username,
		Details: map[string]any{"id": u.ID.String(), "alias_mode": string(u.AliasMode), "alias_value": u.AliasValue, "enabled": u.Enabled},
	})
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) postUserDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.checkCSRF(r); err != nil {
		http.Error(w, "bad csrf", http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	u, err := s.opts.Users.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err := s.opts.Users.Delete(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sp := sessionFromCtx(r.Context())
	s.opts.Audit.Write(r.Context(), audit.Entry{
		Actor: sp.Name, Action: audit.ActionUserDelete, Target: u.Username,
		Details: map[string]any{"id": u.ID.String()},
	})
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) postUserReset(w http.ResponseWriter, r *http.Request) {
	if err := s.checkCSRF(r); err != nil {
		http.Error(w, "bad csrf", http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	u, err := s.opts.Users.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	newPW := generatePassword()
	if err := s.opts.Users.ResetPassword(r.Context(), id, newPW); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sp := sessionFromCtx(r.Context())
	s.opts.Audit.Write(r.Context(), audit.Entry{
		Actor: sp.Name, Action: audit.ActionPasswordReset, Target: u.Username,
		Details: map[string]any{"id": u.ID.String()},
	})
	v := userFormView{
		Title:       "Password reset",
		User:        sp.Name,
		CSRF:        s.csrf(w),
		IsNew:       false,
		Action:      fmt.Sprintf("/admin/users/%s", u.ID),
		NewPassword: newPW,
	}
	v.Form.ID = u.ID.String()
	v.Form.Username = u.Username
	v.Form.AliasMode = string(u.AliasMode)
	v.Form.AliasValue = u.AliasValue
	v.Form.Enabled = u.Enabled
	s.render(w, tplUserForm, v)
}

// --- Audit & health -------------------------------------------------------

type auditView struct {
	Title, Flash, Error, User, CSRF string
	Entries                         []auditRow
}

type auditRow struct {
	At          time.Time
	Actor       string
	Action      string
	Target      string
	DetailsJSON template.HTML
}

func (s *Server) getAudit(w http.ResponseWriter, r *http.Request) {
	entries, err := s.opts.Audit.List(r.Context(), 200)
	view := auditView{Title: "Audit log", User: sessionFromCtx(r.Context()).Name, CSRF: s.csrf(w)}
	if err != nil {
		view.Error = err.Error()
	}
	for _, e := range entries {
		raw, _ := json.MarshalIndent(e.Details, "", "  ")
		view.Entries = append(view.Entries, auditRow{
			At: e.At, Actor: e.Actor, Action: e.Action, Target: e.Target,
			DetailsJSON: template.HTML(template.HTMLEscapeString(string(raw))),
		})
	}
	s.render(w, tplAudit, view)
}

type healthView struct {
	Title, Flash, Error, User, CSRF string
	DBOK                            bool
	DBError                         string
	GraphOK                         bool
	GraphError                      string
}

func (s *Server) getHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	v := healthView{Title: "Health", User: sessionFromCtx(r.Context()).Name, CSRF: s.csrf(w)}
	if s.opts.DB != nil {
		if err := s.opts.DB.Ping(ctx); err != nil {
			v.DBError = err.Error()
		} else {
			v.DBOK = true
		}
	} else {
		v.DBOK = true
	}
	if s.opts.Graph != nil {
		if err := s.opts.Graph.Ping(ctx); err != nil {
			v.GraphError = err.Error()
		} else {
			v.GraphOK = true
		}
	} else {
		v.GraphError = "not configured"
	}
	s.render(w, tplHealth, v)
}

// --- helpers --------------------------------------------------------------

func (s *Server) render(w http.ResponseWriter, t *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "base", data); err != nil {
		s.log.Error("template exec failed", "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

func (s *Server) renderUserFormError(w http.ResponseWriter, r *http.Request, isNew bool, action, username, mode, aliasVal string, enabled bool, password, errMsg string) {
	v := userFormView{
		Title:  "New user",
		User:   sessionFromCtx(r.Context()).Name,
		CSRF:   s.csrf(w),
		Error:  errMsg,
		IsNew:  isNew,
		Action: action,
	}
	v.Form.Username = username
	v.Form.AliasMode = mode
	v.Form.AliasValue = aliasVal
	v.Form.Enabled = enabled
	v.GeneratedPW = password
	s.render(w, tplUserForm, v)
}

func generatePassword() string {
	b := make([]byte, 18)
	_, _ = io.ReadFull(rand.Reader, b)
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=")
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

