package redact_test

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

// T-19 and T-08 (an error on a URL with the token in path and query): ErrText keeps Op and the
// inner error, the URL becomes scheme and host, and the rest is scrubbed.
func TestErrText(t *testing.T) {
	sec := host.Secrets(t)
	tok, dd := botToken(sec), sec.New()
	planted := redact.Needles{{Key: "telegram.token", Value: tok, Kind: redact.KindChat},
		{Key: "duckdns.token", Value: dd, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, nil)
	inner := errors.New("connection refused")
	ue := &url.Error{Op: "Post", URL: "https://api.telegram.example/bot" + tok + "/sendMessage", Err: inner}
	if got := redact.ErrText(ue, s); got != "Post https://api.telegram.example/...: connection refused" {
		t.Errorf("url.Error: %q", got)
	}
	wrapped := fmt.Errorf("dyndns update: %w",
		&url.Error{Op: "Get", URL: "https://www.duckdns.example/update?domains=x&token=" + dd, Err: inner})
	got := redact.ErrText(wrapped, s)
	if got != "dyndns update: Get \"https://www.duckdns.example/...\": connection refused" {
		t.Errorf("wrapped: %q", got)
	}
	redacttest.NoLeak(t, []byte(got+redact.ErrText(ue, s)), planted, redacttest.MinPart)
	plain := fmt.Errorf("auth failed with token=%s", dd)
	if strings.Contains(redact.ErrText(plain, s), dd) || redact.ErrText(nil, s) != "" {
		t.Errorf("a plain error not scrubbed")
	}
}
