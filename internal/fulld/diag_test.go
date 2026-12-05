//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
)

// TestSettingsDiagNoSecret (SMALLGAPS b): secret keys are named, never valued; comments are
// dropped; a credential inside a plain value is scrubbed; plain values stay.
func TestSettingsDiagNoSecret(t *testing.T) {
	text := "# token = 123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawx\n[telegram]\ntoken = 123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawx\n" +
		"enabled = yes\n[speedtest]\nduration = 10\nmy_password = hunter22secret\n[collector]\nurl = https://user:pa55word@example.com/up\n"
	d := settingsValues(text, schema.Load())
	b, _ := json.Marshal(d)
	for _, leak := range []string{"AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawx", "hunter22secret", "pa55word"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("%s in %s", leak, b)
		}
	}
	if d.Values["speedtest.duration"] != "10" || d.Values["telegram.enabled"] != "yes" {
		t.Fatalf("values %v", d.Values)
	}
	if _, ok := d.Values["telegram.token"]; ok || len(d.Redacted) < 2 {
		t.Fatalf("redacted %v values %v", d.Redacted, d.Values)
	}
}

// TestServicesDiag: every product service is reported with a state.
func TestServicesDiag(t *testing.T) {
	p := Places{StateRoot: t.TempDir()}
	got := p.servicesDiag(clock.New(nil, nil))(context.Background()).(map[string]string)
	for _, name := range []string{"nmbd", "netd", "adblock", "wg", "bot", "ookla", "update"} {
		if got[name] == "" {
			t.Errorf("%s missing in %v", name, got)
		}
	}
}
