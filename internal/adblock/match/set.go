//go:build !router

// Package match decides whether a name is blocked (brief N-12 4.3): the compiled set of the
// enabled lists and the user's rules, in Python's order (adblock.py@ad3758c:568-619).
package match

import (
	"bytes"
	"slices"
	"sort"
	"strings"
)

// Set is a sorted arena of names with their labels reversed ("com.example.ads"), without
// duplicates and without names a parent already covers; an entry blocks the name and every name
// below it (brief N-12 4.3.1). No pointers inside, so the collector does not scan it.
type Set struct {
	arena []byte
	off   []uint32 // start of each entry; the end is the next start
}

// Reverse turns "ads.example.com" (no trailing dot, lower case) into "com.example.ads".
func Reverse(name string) string {
	l := strings.Split(name, ".")
	slices.Reverse(l)
	return strings.Join(l, ".")
}

// Build makes the set from lower-case names without a trailing dot.
func Build(names []string) *Set {
	rev := make([]string, 0, len(names))
	for _, n := range names {
		if n != "" {
			rev = append(rev, Reverse(n))
		}
	}
	sort.Strings(rev)
	s := &Set{}
	last := ""
	for _, r := range rev {
		if last != "" && (r == last || strings.HasPrefix(r, last+".")) {
			continue // covered by a parent (sorted: a parent comes first)
		}
		s.off = append(s.off, uint32(len(s.arena))) // #nosec G115 -- the arena is capped below 4 GiB by the compiler's limits
		s.arena = append(s.arena, r...)
		last = r
	}
	return s
}

// Len is the number of entries.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return len(s.off)
}

func (s *Set) entry(i int) []byte {
	end := len(s.arena)
	if i+1 < len(s.off) {
		end = int(s.off[i+1])
	}
	return s.arena[s.off[i]:end]
}

func (s *Set) has(rev []byte) bool {
	i := sort.Search(len(s.off), func(i int) bool { return bytes.Compare(s.entry(i), rev) >= 0 })
	return i < len(s.off) && bytes.Equal(s.entry(i), rev)
}

// Covers says whether the name (lower case, no trailing dot) or one of its parents is an entry.
func (s *Set) Covers(name string) bool {
	if s.Len() == 0 || name == "" {
		return false
	}
	rev := []byte(Reverse(name))
	for i := 0; i <= len(rev); i++ {
		if (i == len(rev) || rev[i] == '.') && s.has(rev[:i]) {
			return true
		}
	}
	return false
}

// Names is the set as names in their normal order (for the compiled file).
func (s *Set) Names() []string {
	out := make([]string, 0, s.Len())
	for i := range s.Len() {
		out = append(out, Reverse(string(s.entry(i))))
	}
	return out
}
