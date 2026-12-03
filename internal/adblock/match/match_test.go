//go:build !router

package match

import (
	"regexp"
	"testing"
)

// Exact and parent matching, covered-entry pruning, allow over deny, regex order (Python's tests
// test_adblock.py@ad3758c:74-91 as cases).
func TestDecide(t *testing.T) {
	list := Build([]string{"ads.example.com", "x.ads.example.com", "tracker.example.net", "ads.example.com"})
	if list.Len() != 2 {
		t.Fatalf("pruning: %v", list.Names())
	}
	r := &Rules{List: list, Allow: Build([]string{"ok.ads.example.com"}), Deny: Build([]string{"bad.example.org"}),
		AllowRegex: []*regexp.Regexp{regexp.MustCompile(`^keep\.`)}, DenyRegex: []*regexp.Regexp{regexp.MustCompile(`doubleclick`)}}
	for _, c := range []struct {
		name  string
		block bool
		kind  string
	}{
		{"ads.example.com.", true, KindList}, {"A.Ads.Example.COM", true, KindList}, {"example.com", false, KindNone},
		{"notads.example.com", false, KindNone}, {"ok.ads.example.com", false, KindAllow}, {"x.ok.ads.example.com", false, KindAllow},
		{"keep.ads.example.com", false, KindAllowRegex}, {"bad.example.org", true, KindDeny}, {"z.doubleclick.example", true, KindDenyRegex},
	} {
		if b, k := r.Decide(c.name); b != c.block || k != c.kind {
			t.Errorf("%s: %v %q", c.name, b, k)
		}
	}
	var none *Rules
	if b, _ := none.Decide("ads.example.com"); b {
		t.Error("no rules blocked")
	}
}

func BenchmarkCovers(b *testing.B) {
	names := make([]string, 150000)
	for i := range names {
		names[i] = "host" + string(rune('a'+i%26)) + itoa(i) + ".example.com"
	}
	s := Build(names)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Covers("a.b.c.hostq99.example.com")
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for ; i > 0; i /= 10 {
		d = append([]byte{byte('0' + i%10)}, d...)
	}
	return string(d)
}
