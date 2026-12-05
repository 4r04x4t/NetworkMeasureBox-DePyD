//go:build !router

package match

import (
	"errors"
	"regexp"
	"regexp/syntax"
	"strings"
)

// The owner's regular expressions (package ADB-LISTS 2). Go's RE2 runs in time linear in the
// name, so no pattern can backtrack; the bounds below also cap the work per query: a pattern has
// at most MaxRegexLen bytes and MaxRegexInsts program steps, and all patterns together at most
// MaxRegexCost steps, so one query costs at most MaxRegexCost x 253 steps.
const (
	MaxRegexLen   = 150
	MaxRegex      = 64   // patterns per kind
	MaxRegexInsts = 500  // program size of one pattern
	MaxRegexCost  = 6000 // program size of all patterns of both kinds
	regexChars    = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_^$*+?()[]{}|\\,:"
)

// ErrRegex is a pattern refused by the grammar or the bounds.
var ErrRegex = errors.New("regex refused")

// Regex compiles one pattern as untrusted input: ASCII from regexChars only (no space, quote or
// angle bracket reaches a log or a page), 1..MaxRegexLen bytes, a valid RE2 of at most
// MaxRegexInsts steps. Matching ignores case, as Python's re.IGNORECASE did; it gives the
// compiled form and its step count.
func Regex(pat string) (*regexp.Regexp, int, error) {
	if pat == "" || len(pat) > MaxRegexLen || strings.Trim(pat, regexChars) != "" {
		return nil, 0, ErrRegex
	}
	tree, err := syntax.Parse(pat, syntax.Perl|syntax.FoldCase)
	if err != nil {
		return nil, 0, ErrRegex
	}
	prog, err := syntax.Compile(tree.Simplify())
	if err != nil || len(prog.Inst) > MaxRegexInsts {
		return nil, 0, ErrRegex
	}
	re, err := regexp.Compile("(?i)" + pat)
	if err != nil {
		return nil, 0, ErrRegex
	}
	return re, len(prog.Inst), nil
}

// Regexes compiles a kept list in order; a pattern that no longer compiles, or that would pass
// the total cost left, is skipped. It gives the cost used.
func Regexes(pats []string, budget int) ([]*regexp.Regexp, int) {
	var out []*regexp.Regexp
	used := 0
	for _, p := range pats {
		re, cost, err := Regex(p)
		if err != nil || used+cost > budget {
			continue
		}
		out = append(out, re)
		used += cost
	}
	return out, used
}
