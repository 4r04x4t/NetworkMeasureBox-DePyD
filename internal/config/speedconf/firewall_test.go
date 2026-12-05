//go:build !router

package speedconf

import "testing"

// [firewall] enforce: only a plain true turns it on; anything odd stays off with a code.
func TestFirewallEnforce(t *testing.T) {
	cases := map[string]struct {
		on   bool
		code string
	}{
		"[firewall]\nenforce = true\n":     {true, ""},
		"[firewall]\nenforce = off\n":      {false, ""},
		"[firewall]\nenforce = maybe\n":    {false, "bad_value"},
		"[web]\nenforce = true\n":          {false, ""},
		"[firewall]\nenforce = true # x\n": {false, "bad_value"},
	}
	for text, want := range cases {
		on, code := FirewallEnforce(confDir(t, text))
		if on != want.on || code != want.code {
			t.Errorf("%q: %v %q", text, on, code)
		}
	}
	if on, code := FirewallEnforce(confDir(t, "")); on || code != "" {
		t.Errorf("missing file: %v %q", on, code)
	}
}
