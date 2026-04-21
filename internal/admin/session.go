package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// sessionPayload is stored signed in the session cookie.
type sessionPayload struct {
	Sub       string    `json:"sub"`
	Name      string    `json:"name,omitempty"`
	Email     string    `json:"email,omitempty"`
	ExpiresAt time.Time `json:"exp"`
	Nonce     string    `json:"n"`
}

// oauthState is stored temporarily while the user is at the IdP. Signed and
// placed in a short-lived cookie separate from the session cookie.
type oauthState struct {
	State        string    `json:"s"`
	PKCEVerifier string    `json:"v"`
	Nonce        string    `json:"n"`
	Redirect     string    `json:"r,omitempty"`
	CreatedAt    time.Time `json:"t"`
}

const (
	sessionCookie = "sog_session"
	oauthCookie   = "sog_oauth"
	oauthTTL      = 10 * time.Minute
)

type cookieSigner struct {
	key []byte
}

func newCookieSigner(secret string) *cookieSigner {
	// Derive a fixed-length key from the configured session secret.
	sum := sha256.Sum256([]byte(secret))
	return &cookieSigner{key: sum[:]}
}

// encode marshals v to JSON, signs it, and returns a base64 token of the form
// <payload_b64>.<sig_b64>.
func (c *cookieSigner) encode(v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(body)
	sig := c.sign(b64)
	return b64 + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (c *cookieSigner) decode(token string, v any) error {
	dot := -1
	for i := len(token) - 1; i >= 0; i-- {
		if token[i] == '.' {
			dot = i
			break
		}
	}
	if dot <= 0 {
		return errors.New("invalid token")
	}
	b64 := token[:dot]
	sigB64 := token[dot+1:]
	wantSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return err
	}
	gotSig := c.sign(b64)
	if !hmac.Equal(wantSig, gotSig) {
		return errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func (c *cookieSigner) sign(msg string) []byte {
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("rand: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func setCookie(w http.ResponseWriter, name, value string, ttl time.Duration, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(ttl),
	})
}

func clearCookie(w http.ResponseWriter, name string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
}
