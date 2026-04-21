package alias

import (
	"testing"

	"github.com/kurotch321/smtp-oauth-gateway/internal/users"
)

func TestResolverDecide(t *testing.T) {
	r, err := NewResolver("homelab@example.ne.jp")
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	cases := []struct {
		name      string
		u         users.User
		req       string
		want      string
		rewritten bool
	}{
		{"none empty", users.User{AliasMode: users.AliasNone}, "", "homelab@example.ne.jp", false},
		{"none match", users.User{AliasMode: users.AliasNone}, "homelab@example.ne.jp", "homelab@example.ne.jp", false},
		{"none mismatch", users.User{AliasMode: users.AliasNone}, "other@example.ne.jp", "homelab@example.ne.jp", true},
		{"plus matched", users.User{AliasMode: users.AliasPlus, AliasValue: "scanner"}, "homelab+scanner@example.ne.jp", "homelab+scanner@example.ne.jp", false},
		{"plus empty req", users.User{AliasMode: users.AliasPlus, AliasValue: "scanner"}, "", "homelab+scanner@example.ne.jp", false},
		{"plus case insensitive", users.User{AliasMode: users.AliasPlus, AliasValue: "Scanner"}, "HOMELAB+Scanner@example.ne.jp", "homelab+Scanner@example.ne.jp", false},
		{"full matched", users.User{AliasMode: users.AliasFull, AliasValue: "home@example.ne.jp"}, "home@example.ne.jp", "home@example.ne.jp", false},
		{"full mismatch", users.User{AliasMode: users.AliasFull, AliasValue: "home@example.ne.jp"}, "bogus@example.ne.jp", "home@example.ne.jp", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, rew, err := r.Decide(&c.u, c.req)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != c.want {
				t.Errorf("addr = %q, want %q", got, c.want)
			}
			if rew != c.rewritten {
				t.Errorf("rewritten = %v, want %v", rew, c.rewritten)
			}
		})
	}
}

func TestValidateAlias(t *testing.T) {
	tests := []struct {
		mode  users.AliasMode
		value string
		ok    bool
	}{
		{users.AliasNone, "", true},
		{users.AliasNone, "x", false},
		{users.AliasPlus, "scanner", true},
		{users.AliasPlus, "", false},
		{users.AliasPlus, "has space", false},
		{users.AliasPlus, "has@at", false},
		{users.AliasFull, "a@b", true},
		{users.AliasFull, "noat", false},
		{users.AliasFull, "", false},
	}
	for _, c := range tests {
		err := users.ValidateAlias(c.mode, c.value)
		if (err == nil) != c.ok {
			t.Errorf("ValidateAlias(%s,%q) err=%v ok=%v", c.mode, c.value, err, c.ok)
		}
	}
}
