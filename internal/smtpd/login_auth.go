package smtpd

import (
	"errors"

	"github.com/emersion/go-sasl"
)

// loginServer implements the non-standard but widely used "LOGIN" SASL
// mechanism. The client sends credentials in two prompts: Username: / Password:
//
// Implemented here because emersion/go-sasl intentionally does not ship a
// server-side LOGIN implementation.
type loginServer struct {
	auth func(username, password string) error
	step int
	user string
}

func newLoginServer(authenticator func(username, password string) error) sasl.Server {
	return &loginServer{auth: authenticator}
}

func (l *loginServer) Next(response []byte) (challenge []byte, done bool, err error) {
	switch l.step {
	case 0:
		l.step++
		return []byte("Username:"), false, nil
	case 1:
		l.user = string(response)
		l.step++
		return []byte("Password:"), false, nil
	case 2:
		password := string(response)
		if err := l.auth(l.user, password); err != nil {
			return nil, true, err
		}
		return nil, true, nil
	}
	return nil, true, errors.New("login: too many steps")
}
