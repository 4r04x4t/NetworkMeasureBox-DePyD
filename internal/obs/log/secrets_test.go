package log

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

// seededSecrets are the made-up secrets of T-C03-15 (F-06 host.Secrets): one per kind the brief
// names, all of the test bed's token form.
func seededSecrets(s *host.SecretSet) map[string]string {
	kinds := []string{"token", "password", "psk", "pppoe_user", "chat_id", "dyndns_name", "circuit_id",
		"portal_password", "card_number", "wg_qr_text", "wg_conf", "wifi_password"}
	out := make(map[string]string, len(kinds))
	for _, k := range kinds {
		out[k] = s.New()
	}
	return out
}

// T-C03-15 (T-LOG-6; REQ-RM-1071, REQ-RM-1366, REQ-DV-0023, REQ-CL-0391, REQ-RM-0130..0135,
// REQ-TS-0169, KF-0275): seeded secrets in msg, err, Str values and stacks never reach the ring,
// the stream, the file or the tail; a secret-named field is refused by its name only; a private
// address stays. This run is against the fake scrubber: C-04's real scrubber replaces it once
// C-04 exists, and the gate must refuse a release while only this ran (notes 6, request R6).
func TestSecretsNeverInALine(t *testing.T) {
	ss := host.Secrets(t)
	sec := seededSecrets(ss)
	f := compFolders(t, "netd")
	b := newBed(t)
	for _, v := range sec {
		b.scrub.seed(v)
	}
	b.scrub.seed("TestSecretsNeverInALine") // a "secret" in the call-site stack's function name
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	private := netip.AddrFrom4([4]byte{10, 0, 0, 7}).String()
	for kind, v := range sec {
		l.Error("seeded_"+kind, "seen "+v, errors.New("err "+v), Str("detail", "value "+v), Str("lan", private))
		l.Warn("named_"+kind, "named", Str(kind, v))
	}
	b.core.Close()
	file, tail := readAll(t, f.logPath), readAll(t, f.persistPath)
	if !strings.Contains(string(file), "seeded_token") || !strings.Contains(string(tail), "seeded_token") {
		t.Fatalf("the file (%d bytes) or the tail (%d bytes) did not get the lines", len(file), len(tail))
	}
	ss.Check("stream", []byte(b.out.String()))
	ss.Check("ring", ringText(b))
	ss.Check("file", file)
	ss.Check("tail", tail)
	if strings.Contains(b.out.String(), "TestSecretsNeverInALine") {
		t.Error("the stack was not scrubbed")
	}
	if !strings.Contains(b.out.String(), `"lan":"`+private+`"`) {
		t.Error("a private address was masked")
	}
	for _, kind := range []string{"password", "psk", "pppoe_user", "chat_id"} {
		got := b.lines("named_" + kind)
		if len(got) != 1 || got[0]["values"].(map[string]any)[keyRefused] != kind {
			t.Errorf("a %s field was not refused by its name: %v", kind, got)
		}
	}
}

func ringText(b *bed) []byte {
	var out []byte
	for _, r := range allRecords(b.core) {
		out = append(append(out, r...), '\n')
	}
	return out
}

// T-C03-67 (O-F04-295, O-F04-323): without a scrubber every free-text field is withheld and
// counted, codes and numbers are written; the scrubber can be taken away and given back at run
// time.
func TestNoScrubberFailsClosed(t *testing.T) {
	ss := host.Secrets(t)
	secret := ss.New()
	b := newBed(t, func(o *Options) { o.Scrubber = nil })
	l := b.logger(CompWeb(), ComponentOptions{})
	l.Error("login_failed", "user "+secret, errors.New(secret), Str("user", secret), Code("reason", "denied"), Int("tries", 3))
	got := b.lines("login_failed")
	if len(got) != 1 {
		t.Fatalf("%d lines", len(got))
	}
	v := got[0]["values"].(map[string]any)
	if got[0]["msg"] != withheldMsg || got[0]["err"] != nil || got[0]["stack"] != nil || v["user"] != nil ||
		v[keyWithheld] != 4.0 || v["reason"] != "denied" || v["tries"] != 3.0 {
		t.Errorf("without a scrubber: %v", got[0])
	}
	b.scrub.seed(secret)
	b.core.SetScrubber(b.scrub)
	l.Info("back", "scrubbed "+secret)
	if got := b.lines("back"); len(got) != 1 || got[0]["msg"] != "scrubbed [REDACTED_SECRET]" {
		t.Errorf("with the scrubber back: %v", got)
	}
	b.core.Close()
	ss.Check("stream", []byte(b.out.String()))
}
