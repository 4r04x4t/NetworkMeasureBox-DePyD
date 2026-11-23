package redact_test

import (
	"strconv"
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
	lengths := 0
	for n := 60000; n <= 140000; n += stride(1000, 5000) {
		lengths++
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
		t.Errorf("%d of %d lengths not idempotent", bad, lengths)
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

// 4.1 point 2, T-33 (sixth check, m1): a line that is one run of markers up to a name after a
// cut. The name is read on its own text ("secret") and starts the line, so the line is a
// header-like line, masked to its end, as a pass over the whole line reads it. The region after
// the cut has only a window of the line before it; it starts the line for that rule because the
// output line so far is one run of name characters and markers (outBroken).
func TestNameRunFromLineStartAfterCut(t *testing.T) {
	var ins []string
	for _, first := range []string{"", "first line\n"} { // with a line before: the line feed starts the run
		for _, n := range []int{3700, 4000, 6000} {
			ins = append(ins, first+strings.Repeat(mSecret, n)+"secret: "+pw7+" qv2x\n")
		}
	}
	for _, in := range ins {
		for _, p := range longProfiles() {
			s := build(t, p, nil)
			got := longChecked(t, s, strconv.Itoa(len(in)), in, true, pw7, "qv2x")
			if !strings.HasSuffix(got, "secret: "+mSecret+"\n") {
				t.Errorf("%d bytes %v: the output ends in %q", len(in), p, got[max(0, len(got)-60):])
			}
		}
	}
}
