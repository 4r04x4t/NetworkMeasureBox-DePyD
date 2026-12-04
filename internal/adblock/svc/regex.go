//go:build !router

package svc

import (
	"slices"

	"nmb/internal/adblock/match"
)

// The owner's regular expressions and the query log switch (package ADB-LISTS).

// Rule kinds of rules.set.
const (
	kindAllow      = "allow"
	kindDeny       = "deny"
	kindAllowRegex = "allow_regex"
	kindDenyRegex  = "deny_regex"
)

// patterns keeps the valid, distinct patterns of a loaded state, in order, at most match.MaxRegex.
func patterns(in []string) []string {
	var out []string
	for _, p := range in {
		if _, _, err := match.Regex(p); err == nil && !slices.Contains(out, p) && len(out) < match.MaxRegex {
			out = append(out, p)
		}
	}
	return out
}

// regexCost is the program size of every kept pattern.
func regexCost(st State) int {
	_, a := match.Regexes(st.AllowRegex, match.MaxRegexCost)
	_, d := match.Regexes(st.DenyRegex, match.MaxRegexCost)
	return a + d
}

// setRegex adds or removes one pattern; a pattern over the bounds is refused, not cut.
func (s *Service) setRegex(kind, pat string, on bool) Reply {
	_, cost, err := match.Regex(pat)
	if err != nil {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	pats := &s.st.AllowRegex
	if kind == kindDenyRegex {
		pats = &s.st.DenyRegex
	}
	i := slices.Index(*pats, pat)
	code := ""
	switch {
	case on && i < 0 && (len(*pats) >= match.MaxRegex || regexCost(s.st)+cost > match.MaxRegexCost):
		code = "full"
	case on && i < 0:
		*pats = append(*pats, pat)
	case !on && i >= 0:
		*pats = slices.Delete(*pats, i, i+1)
	}
	s.mu.Unlock()
	if code != "" {
		return Reply{Code: code}
	}
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}

// setQueryLog switches the query log; off also empties it.
func (s *Service) setQueryLog(on *bool) Reply {
	if on == nil {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	s.st.QueryLogOff = !*on
	s.mu.Unlock()
	s.h.Log.SetOn(*on)
	s.saveDay()
	return Reply{OK: true}
}
