package smtpd

import (
	"strings"
	"testing"
)

func TestEnsureFromHeader_Insert(t *testing.T) {
	in := "Subject: hi\r\n\r\nbody\r\n"
	out := string(ensureFromHeader([]byte(in), "homelab+scanner@example.com"))
	if !strings.HasPrefix(out, "From: homelab+scanner@example.com\r\n") {
		t.Fatalf("expected From inserted at top: %q", out)
	}
	if !strings.Contains(out, "\r\n\r\nbody") {
		t.Fatalf("body boundary lost: %q", out)
	}
}

func TestEnsureFromHeader_Replace(t *testing.T) {
	in := "Subject: hi\r\nFrom: old@example.com\r\nTo: x@y\r\n\r\nbody"
	out := string(ensureFromHeader([]byte(in), "new@example.com"))
	if strings.Contains(out, "old@example.com") {
		t.Fatalf("old From not replaced: %q", out)
	}
	if !strings.Contains(out, "From: new@example.com\r\n") {
		t.Fatalf("new From missing: %q", out)
	}
	if !strings.Contains(out, "\r\n\r\nbody") {
		t.Fatalf("body lost: %q", out)
	}
}

func TestEnsureFromHeader_MultilineFrom(t *testing.T) {
	// Folded From header per RFC 5322.
	in := "From: Old\r\n  Name <old@example.com>\r\nSubject: hi\r\n\r\nbody"
	out := string(ensureFromHeader([]byte(in), "new@example.com"))
	if strings.Contains(out, "old@example.com") {
		t.Fatalf("old From not replaced: %q", out)
	}
	if !strings.Contains(out, "From: new@example.com\r\n") {
		t.Fatalf("new From missing: %q", out)
	}
	if !strings.Contains(out, "Subject: hi") {
		t.Fatalf("subject lost: %q", out)
	}
}

func TestEnsureFromHeader_NoBodyBoundary(t *testing.T) {
	in := "Subject: hi"
	out := string(ensureFromHeader([]byte(in), "a@b"))
	if !strings.HasPrefix(out, "From: a@b\r\n\r\n") {
		t.Fatalf("expected inserted From then blank line: %q", out)
	}
}
