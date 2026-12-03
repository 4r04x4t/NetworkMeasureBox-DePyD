//go:build !router

package match

import (
	"regexp"
	"strings"
)

// Kinds of a decision (the query log's rule kinds, brief N-12 4.7.2).
const (
	KindNone       = ""
	KindAllow      = "allow"
	KindAllowRegex = "allow_regex"
	KindDeny       = "deny"
	KindDenyRegex  = "deny_regex"
	KindList       = "list"
)

// Rules is one immutable snapshot of what blocks (swapped whole on a change).
type Rules struct {
	Allow, Deny           *Set
	AllowRegex, DenyRegex []*regexp.Regexp
	List                  *Set
}

// Decide gives whether name ("ads.example.com." or without the dot, any case) is blocked and by
// which rule: allow exact or parent, allow regex, deny exact or parent, deny regex, the list.
func (r *Rules) Decide(name string) (bool, string) {
	if r == nil {
		return false, KindNone
	}
	n := strings.TrimSuffix(strings.ToLower(name), ".")
	switch {
	case r.Allow.Covers(n):
		return false, KindAllow
	case anyMatch(r.AllowRegex, n):
		return false, KindAllowRegex
	case r.Deny.Covers(n):
		return true, KindDeny
	case anyMatch(r.DenyRegex, n):
		return true, KindDenyRegex
	case r.List.Covers(n):
		return true, KindList
	}
	return false, KindNone
}

func anyMatch(res []*regexp.Regexp, n string) bool {
	for _, re := range res {
		if re.MatchString(n) {
			return true
		}
	}
	return false
}
