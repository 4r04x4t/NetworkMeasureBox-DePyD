package redact_test

import (
	"strings"
	"testing"

	"nmb/internal/redact"
)

// 4.11, T-33 (fifth check, M-B): a long run of name characters, an e-mail address that the
// region after the cut finds with a local part reaching back into the output already written,
// and a pair after it. The region is settled with that output as it was written (clear), so the
// name before ':' reaches the line's start, as a later pass reads it (a header-like line).
func TestLineStartNameAfterCut(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	bad := 0
	for n := 60000; n <= 140000; n += 1000 {
		in := strings.Repeat("0", n) + "a@" + "example.comsecret:" + pw7 + " qv2x\n"
		once := s.Scrub(nil, []byte(in))
		if strings.Contains(string(once), pw7) {
			t.Errorf("%d: the value is clear", n)
		}
		if string(s.Scrub(nil, once)) != string(once) {
			bad++
			if bad < 4 {
				t.Errorf("%d: not idempotent", n)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of 81 lengths not idempotent", bad)
	}
}

// 4.1 point 2, 11.6/11.8 (fifth check, M-A): a name with a marker in it is judged on its own
// text, and a name whose own text after the marker is secret is a secret name: its value is
// masked as it is without the marker. (A name that is secret only by the letters inside a
// genuine marker is the exception of 11.6.)
func TestNameAfterMarkerByItsOwnText(t *testing.T) {
	for _, in := range []string{
		`{"word [REDACTED_SECRET]password":"` + pw7 + `"}`,
		`{"[REDACTED_EMAIL] token": "` + pw7 + `"}`,
		`x [MAC-01]secret=` + pw7 + ` y`,
		`x word[REDACTED_SECRET]api_key: ` + pw7 + ` y`,
		`Bearer="qv1x[REDACTED_SECRET]password":"` + pw7 + `"`,
	} {
		for _, p := range allProfiles() {
			s := build(t, p, nil)
			if got := longChecked(t, s, in, in, true, pw7); strings.Contains(got, pw7) {
				t.Errorf("%v %q: got %q", p, in, got)
			}
		}
	}
}
