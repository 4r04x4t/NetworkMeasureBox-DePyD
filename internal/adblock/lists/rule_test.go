//go:build !router

package lists

import "testing"

// ADB-LISTS 1: the own lists' grammar: exact names, a wildcard for the name and below it, refusals.
func TestRuleName(t *testing.T) {
	for in, want := range map[string]string{
		"Ads.Example.COM.": "ads.example.com", " *.example.com ": "example.com", "x_y.example.org": "x_y.example.org",
	} {
		if got, ok := RuleName(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "*", "*.", "*.com", "com", "**.example.com", "a.*.example.com", "example.*", "1.2.3.4",
		"localhost", "-a.example.com", "a b.example.com", "ex\x00ample.com", "*.*.example.com"} {
		if got, ok := RuleName(in); ok {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func FuzzRuleName(f *testing.F) {
	for _, s := range []string{"ads.example.com", "*.example.com", "*.", "a..b", "\xff.com"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, ok := RuleName(s)
		if !ok {
			return
		}
		if !Name(n) || len(n) > 253 {
			t.Fatalf("%q gave %q", s, n)
		}
		if again, ok := RuleName(n); !ok || again != n {
			t.Fatalf("not stable: %q -> %q -> %q", s, n, again)
		}
	})
}
