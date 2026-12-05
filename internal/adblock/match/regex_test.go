//go:build !router

package match

import (
	"strings"
	"testing"
)

// ADB-LISTS 2: the regex grammar, its bounds and a refusal for each.
func TestRegex(t *testing.T) {
	for _, p := range []string{`^ads?\.`, `(^|\.)doubleclick\.net$`, `track[0-9]{1,3}`, `AdS`} {
		if _, _, err := Regex(p); err != nil {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"", strings.Repeat("a", MaxRegexLen+1), "(", "a{2,1}", "a b", "<script>", `"x"`,
		"a{1000}", "(a{100}){100}", "x/y", "é"} {
		if _, _, err := Regex(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	re, _, _ := Regex(`^ADS\.`)
	if !re.MatchString("ads.example.com") {
		t.Error("case is not ignored")
	}
}

// The total cost bounds the work per query: the patterns past it are skipped.
func TestRegexesBudget(t *testing.T) {
	big := `[a-z]{1,40}x`
	_, one, err := Regex(big)
	if err != nil || one < 50 {
		t.Fatalf("cost %d %v", one, err)
	}
	got, used := Regexes([]string{big, big, big, "(", `^ok$`}, 2*one+10)
	if len(got) != 3 || used > 2*one+10 {
		t.Fatalf("%d patterns, cost %d", len(got), used)
	}
}

func FuzzRegex(f *testing.F) {
	for _, s := range []string{`^ads\.`, `(a|b)*c`, `[`, `a{1,500}`, `\\`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		re, cost, err := Regex(s)
		if err != nil {
			return
		}
		if cost <= 0 || cost > MaxRegexInsts || len(s) > MaxRegexLen {
			t.Fatalf("%q: cost %d", s, cost)
		}
		_ = re.MatchString(strings.Repeat("a.", 126))
	})
}
