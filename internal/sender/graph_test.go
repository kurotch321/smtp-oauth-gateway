package sender

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildSendMailPayload(t *testing.T) {
	raw := []byte("From: homelab+scanner@example.com\r\nTo: me@example.com\r\nSubject: hello\r\n\r\nworld")
	got, err := buildSendMailPayload("homelab+scanner@example.com", []string{"me@example.com"}, raw, true)
	if err != nil {
		t.Fatalf("buildSendMailPayload: %v", err)
	}
	var req sendMailRequest
	if err := json.Unmarshal(got, &req); err != nil {
		t.Fatalf("json: %v", err)
	}
	if !req.SaveToSentItems {
		t.Errorf("saveToSentItems lost")
	}
	if req.Message.Subject != "hello" {
		t.Errorf("subject = %q", req.Message.Subject)
	}
	if req.Message.From == nil || req.Message.From.EmailAddress.Address != "homelab+scanner@example.com" {
		t.Errorf("from = %+v", req.Message.From)
	}
	if len(req.Message.ToRecipients) != 1 || req.Message.ToRecipients[0].EmailAddress.Address != "me@example.com" {
		t.Errorf("to = %+v", req.Message.ToRecipients)
	}
	if len(req.Message.Attachments) != 1 {
		t.Fatalf("expected 1 attachment, got %d", len(req.Message.Attachments))
	}
	decoded, err := base64.StdEncoding.DecodeString(req.Message.Attachments[0].ContentBytes)
	if err != nil {
		t.Fatalf("attachment b64: %v", err)
	}
	if !strings.Contains(string(decoded), "Subject: hello") {
		t.Errorf("attachment did not preserve body: %q", decoded)
	}
}

func TestBuildSendMailPayload_TooLarge(t *testing.T) {
	big := make([]byte, 4*1024*1024)
	_, err := buildSendMailPayload("a@b", []string{"c@d"}, big, false)
	if err == nil {
		t.Fatalf("expected error for oversized message")
	}
}

func TestBackoff(t *testing.T) {
	base := 10 * time.Second
	if d := backoff(base, 1); d != 10*time.Second {
		t.Errorf("attempt=1 got %s", d)
	}
	if d := backoff(base, 2); d != 20*time.Second {
		t.Errorf("attempt=2 got %s", d)
	}
	if d := backoff(base, 3); d != 40*time.Second {
		t.Errorf("attempt=3 got %s", d)
	}
	if d := backoff(base, 100); d > 30*time.Minute {
		t.Errorf("backoff not capped: %s", d)
	}
}
