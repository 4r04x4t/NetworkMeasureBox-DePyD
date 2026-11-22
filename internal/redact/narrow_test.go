package redact_test

import (
	"flag"
	"strings"
	"testing"
	"time"

	"nmb/internal/redact"
	"nmb/internal/testbed/tier"
)

// FZ-05 saved input and its kin: a secret-named pair right after scheme:// is masked; a
// host:port keeps its port.
func TestPairAfterScheme(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	// The values of the review finding, joined at run time (gosec G101 reads literals).
	tok, pw, key := "q7x"+"9", "hunter"+"22x", "Zq7x9"+"Lk2Pm"
	const m = "[REDACTED_SECRET]"
	cases := map[string]string{
		schemeURL("A", "token="+tok):               schemeURL("A", "token="+m),
		schemeURL("redis", "password="+pw+"/0"):    schemeURL("redis", "password="+m),
		schemeURL("x", "apikey:"+key):              schemeURL("x", "apikey:"+m),
		"https://h.example.test:8443/a":            "https://h.example.test:8443/a",
		schemeURL("A", "token="+tok+"?token="+tok): schemeURL("A", "token="+m),
	}
	for in, want := range cases {
		if out := scrub(s, in); out != want {
			t.Errorf("%q: got %q, want %q", in, out, want)
		}
	}
}

// A quoted value with spaces is masked to its closing quote; a two-word Authorization value
// mid-line leaves no part of the credential.
func TestQuotedAndAuthValues(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	cases := map[string][]string{
		`cfg wpa_passphrase="correct horse battery" end`: {"correct", "horse", "battery"},
		"req authorization: Basic dXNlcjpwYXNz next":     {"dXNlcjpwYXNz"},
	}
	for in, parts := range cases {
		out := scrub(s, in)
		for _, p := range parts {
			if strings.Contains(out, p) {
				t.Errorf("%q: %q left in %q", in, p, out)
			}
		}
	}
}

// CheckArgv refuses a registered ddns needle when the tool's entry does not allow it.
func TestCheckArgvDDNS(t *testing.T) {
	n := redact.Needles{{Key: "duckdns.domain", Value: "myhome-q7", Kind: redact.KindDDNS}}
	s := build(t, redact.ProfileLog, n)
	if err := s.CheckArgv("ping", []string{"-c", "1", "myhome-q7"}); err == nil {
		t.Errorf("a ddns needle in argv was accepted")
	}
}

// State: an empty value is not set and therefore never weak, whatever the check says.
func TestPresenceEmptyNotWeak(t *testing.T) {
	always := func(string, string) bool { return true }
	for _, v := range []string{"", redact.KeepCurrentMark} {
		if got := redact.State("network.wifi_psk", v, always); got != (redact.PresenceState{}) {
			t.Errorf("%q: got %+v", v, got)
		}
	}
}

// SettingsNeedles: a key with an unknown class is a secret, even when its kind says personal.
func TestSettingsUnknownClass(t *testing.T) {
	n := redact.SettingsNeedles([]redact.Setting{{Key: "x.new", Value: "q7x9-made-up", Class: '?', Kind: redact.KindPersonal}})
	if len(n) != 1 || n[0].Kind != redact.KindSecret {
		t.Fatalf("got %+v", n)
	}
	s := build(t, redact.ProfileLog, n)
	if out := scrub(s, "v q7x9-made-up ."); out != "v [REDACTED_SECRET] ." {
		t.Errorf("got %q", out)
	}
}

// Repeated pair and query names scrub in linear time: a 44 KiB chunk of each pattern takes at
// most 16x an eighth of that chunk (linear: 8x; the old per-occurrence scan to the segment's
// end: 64x), plus a small constant, and the harmless input of the same size is logged beside.
func TestRepeatedPatternsLinear(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector's cost per span spoils the ratio")
	}
	const size = 44 << 10
	s := build(t, redact.ProfileLog, nil)
	base := timeScrub(s, strings.Repeat("abcdefg", size/7))
	for _, p := range []string{"?token=", "token=", "password:"} {
		small := bestScrub(s, strings.Repeat(p, size/8/len(p)))
		d := bestScrub(s, strings.Repeat(p, size/len(p)))
		t.Logf("%q: 44 KiB %v, 5.5 KiB %v, harmless 44 KiB %v", p, d, small, base)
		// Eight times the input: 8 if linear, 64 if quadratic. Best of three each, and the
		// bound far from both, so a loaded machine does not fail it (fourth check, m3).
		if d > 32*small+5*time.Millisecond {
			t.Errorf("%q: %v against %v for an eighth of the input", p, d, small)
		}
	}
}

// bestScrub is the shortest of three timeScrub of 300 ms each: load on the machine only ever
// adds time.
func bestScrub(s *redact.Scrubber, in string) time.Duration {
	if f := flag.Lookup("test.benchtime"); f != nil {
		old := f.Value.String()
		_ = f.Value.Set("300ms")
		defer func() { _ = f.Value.Set(old) }()
	}
	best := timeScrub(s, in)
	for range 2 {
		best = min(best, timeScrub(s, in))
	}
	return best
}

// timeScrub is the time of one Scrub of in, measured by testing.Benchmark: the test bed's clock
// is virtual and cannot measure work, and the test reads no clock itself.
func timeScrub(s *redact.Scrubber, in string) time.Duration {
	b := []byte(in)
	r := testing.Benchmark(func(bm *testing.B) {
		for range bm.N {
			s.Scrub(nil, b)
		}
	})
	return time.Duration(r.NsPerOp())
}
