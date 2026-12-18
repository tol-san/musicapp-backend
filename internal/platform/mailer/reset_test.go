package mailer

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

func TestResetMessage(t *testing.T) {
	raw, err := message("noise@example.org", "user@example.org", "Reset your Noise 7 password", PasswordReset("0123"))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/alternative" {
		t.Fatalf("unexpected message type %s: %v", kind, err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, want := range []string{"text/plain", "text/html"} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(part.Header.Get("Content-Type"), want) || !bytes.Contains(data, []byte("0123")) || !bytes.Contains(data, []byte("10 minutes")) || bytes.Contains(data, []byte("{{code}}")) {
			t.Errorf("invalid %s reset email", want)
		}
	}
}
