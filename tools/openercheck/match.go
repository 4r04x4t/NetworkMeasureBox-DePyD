package main

import (
	"sort"
	"strings"
)

// target is what a text names: an entry id of the path table or a file name (or the temporary
// prefix) of the allow-list.
type target struct {
	name  string
	entry bool
}

// matcher finds the targets of the allow-list in a text.
type matcher struct {
	targets []target   // longest name first, so the lock wins over the file
	pieces  [][]string // per target: the parts between "." and "/", for the parts rule
}

func newMatcher(a *AllowList) matcher {
	var m matcher
	for _, e := range a.Entries {
		m.targets = append(m.targets, target{name: e, entry: true})
	}
	for _, n := range a.Names {
		m.targets = append(m.targets, target{name: n})
	}
	sort.SliceStable(m.targets, func(i, j int) bool { return len(m.targets[i].name) > len(m.targets[j].name) })
	for _, t := range m.targets {
		m.pieces = append(m.pieces, strings.FieldsFunc(t.name, func(r rune) bool { return r == '.' || r == '/' }))
	}
	return m
}

// match returns the first target a text names. A target counts where it stands as one token:
// the characters around it are no name characters (letters, digits, "_", "-", "."), so
// "/etc/nmb/nmb.conf" and ".nmb.conf.1234.tmp" name the file and "nmb.config" or
// "dnsmasq.conf" do not. A target that ends in "." is a prefix: anything may follow it.
func (m matcher) match(s string) (target, bool) {
	for _, t := range m.targets {
		if containsToken(s, t.name) {
			return t, true
		}
	}
	return target{}, false
}

func containsToken(s, name string) bool {
	prefix := strings.HasSuffix(name, ".")
	for from := 0; from <= len(s)-len(name); {
		i := strings.Index(s[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		before := start == 0 || !nameChar(s[start-1])
		after := prefix || end == len(s) || !nameChar(s[end])
		if before && after {
			return true
		}
		from = start + 1
	}
	return false
}

func nameChar(c byte) bool {
	return c == '_' || c == '-' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c >= 0x80
}

// partsOf returns the first target whose every part is one of the given constant texts (each
// trimmed of "." and "/"): the parts of a name handed to fmt.Sprintf, strings.Join or a "+" of
// variables in one file.
func (m matcher) partsOf(texts map[string]bool) (target, bool) {
	for i, t := range m.targets {
		all := len(m.pieces[i]) > 1
		for _, p := range m.pieces[i] {
			all = all && texts[p]
		}
		if all {
			return t, true
		}
	}
	return target{}, false
}

// piece is the form of a constant text the parts rule compares.
func piece(s string) string { return strings.Trim(s, "./") }
