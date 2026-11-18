package migrate

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzPythonValues fuzzes the steps that read texts of a Python nmb.conf (outside input; review
// round 1): the user agent lines, the plain admin password, the [isp] example values and a
// zone-less time. None panics; a custom agent is the file's own valid text; the status value is
// one of the list; a plain value without an issue is one the reader accepts; a zone-less time is
// one of Python's two layouts.
func FuzzPythonValues(f *testing.F) {
	f.Add("ExampleAgent/2.0", "custom", "secret-1", "1000.0", "2026-01-02T03:04:05")
	f.Add("A/1 (x", "chrome_android", "__KEEP_CURRENT__", "1e3", "2026-01-02T03:04:05.123456")
	f.Add("", "nmb_identity", "a\nb", "NaN", "2026-01-02T03:04:05Z")
	tab := DefaultExampleTable()
	f.Fuzz(func(t *testing.T, ua, mode, plain, down, when string) {
		checkUserAgent(t, ua, mode)
		checkPlain(t, plain)
		v := Values{"isp.name": "Example Fiber Internet", "isp.account_id": "CUST-104928", "isp.circuit_id": "CKT-FIBER-01",
			"isp.contract_down_mbps": down, "isp.contract_up_mbps": "500"}
		_ = tab.ExampleUnconfirmed(v)
		if ZonelessPythonTime(when) && len(when) != len("2026-01-02T03:04:05") && len(when) != len("2026-01-02T03:04:05.123456") {
			t.Fatalf("zone-less time %q", when)
		}
	})
}

func checkUserAgent(t *testing.T, ua, mode string) {
	t.Helper()
	for _, origin := range []Origin{OriginPython, OriginNative} {
		r := ResolveUserAgent(Values{KeyUserAgent: ua, KeyUserAgentMode: mode}, origin, validUA)
		if r.Custom != "" && (r.Custom != ua || !validUA(ua)) {
			t.Fatalf("custom %q from %q", r.Custom, ua)
		}
		if !slices.Contains([]string{"", ModeAutoFresh, ModeCustom, ModePreset, ModeOther}, r.ModeIgnored) {
			t.Fatalf("status %q", r.ModeIgnored)
		}
	}
}

func checkPlain(t *testing.T, plain string) {
	t.Helper()
	if PlainPasswordIssue(plain) == "" && (len(plain) > maxPlainBytes || !utf8.ValidString(plain) ||
		strings.ContainsFunc(plain, isControl) || strings.TrimSpace(plain) == keepMark) {
		t.Fatalf("plain %q accepted", plain)
	}
	if AdminHashNeeded(Values{KeyAdminPlain: plain}) != (plain != "" && PlainPasswordIssue(plain) == "") {
		t.Fatalf("hash step for %q", plain)
	}
}
