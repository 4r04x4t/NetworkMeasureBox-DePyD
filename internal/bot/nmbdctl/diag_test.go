package nmbdctl

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
)

// GAPS-4: /diag reads diag.markdown in parts; only the fixed name and a matching hash are taken.
func TestDiagnostics(t *testing.T) {
	body := "# NetworkMeasureBox diagnostics\n"
	sum := sha256.Sum256([]byte(body))
	h := hex.EncodeToString(sum[:])
	part := answer(VerbReportPart, fmt.Sprintf(`{"data":%q,"last":true}`, base64.StdEncoding.EncodeToString([]byte(body))), nil)
	for _, c := range []struct {
		name, made string
		ok         bool
	}{
		{"good", `{"token":"0123456789abcdef0123456789abcdef","name":"nmb-diagnostics.md","size":%d,"sha256":"%s"}`, true},
		{"other name", `{"token":"0123456789abcdef0123456789abcdef","name":"../x.md","size":%d,"sha256":"%s"}`, false},
		{"dossier name", `{"token":"0123456789abcdef0123456789abcdef","name":"nmb-dossier_x.html","size":%d,"sha256":"%s"}`, false},
	} {
		l, ctx := start(t, answer(VerbDiag, fmt.Sprintf(c.made, len(body), h), nil), part)
		data, name, err := l.Diagnostics(ctx)
		if c.ok != (err == nil) || (c.ok && (string(data) != body || name != "nmb-diagnostics.md")) {
			t.Errorf("%s: %q %q %v", c.name, data, name, err)
		}
		if !c.ok && !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s: %v, want ErrBadAnswer", c.name, err)
		}
	}
}

// LLMB: /ai and /llm take diag.llm's file only under the summary's fixed name.
func TestLLM(t *testing.T) {
	body := "# summary\n"
	sum := sha256.Sum256([]byte(body))
	part := answer(VerbReportPart, fmt.Sprintf(`{"data":%q,"last":true}`, base64.StdEncoding.EncodeToString([]byte(body))), nil)
	for name, ok := range map[string]bool{"nmb-llm-summary.md": true, "nmb-diagnostics.md": false, "../nmb-llm-summary.md": false} {
		made := fmt.Sprintf(`{"token":"0123456789abcdef0123456789abcdef","name":%q,"size":%d,"sha256":"%s"}`, name, len(body), hex.EncodeToString(sum[:]))
		l, ctx := start(t, answer(VerbLLM, made, nil), part)
		data, got, err := l.LLM(ctx)
		if ok != (err == nil) || (ok && (string(data) != body || got != name)) {
			t.Errorf("%s: %q %q %v", name, data, got, err)
		}
	}
}
