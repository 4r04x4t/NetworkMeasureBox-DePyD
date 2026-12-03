package speedconf

import "testing"

// R7/D3-negzero, SEC-OPUS-1: a negative zero cap has the canonical text "0", never "-0", so a
// save of -0 while the effective cap is 0 is no change (D3).
func TestWebCheckNegativeZeroCapIsZero(t *testing.T) {
	tb := NewWebTable(routerLimits())
	for _, in := range []string{"-0", "-0.0", "-0e5", "0", "0.0"} {
		canon, code := tb.Check("daily_cap", in)
		if code != "" || canon != "0" {
			t.Errorf("daily_cap=%q: canonical %q code %q, want \"0\" \"\"", in, canon, code)
		}
	}
}
