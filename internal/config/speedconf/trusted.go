//go:build !router

package speedconf

import (
	"bufio"
	"io"
	"strings"
)

// [web] trusted_interfaces of the general build (package S-02w; briefs S-01g Q1 and S-01h
// D5(a)): the interfaces whose addresses the general web server trusts besides the loopback.
// The key has no row in spec/config/keys.json yet and the speed reader's dialect keeps only
// enabled and actions of [web], so it is read here on its own, through the same checked open
// (openConf), and fails closed: anything that is not a plain list of valid interface names
// gives no list, so only the loopback is trusted.

// trustedKey is the key's name in [web].
const trustedKey = "trusted_interfaces"

// The list's limits: at most maxTrusted names of at most maxIfName bytes (IFNAMSIZ - 1).
const (
	maxTrusted = 16
	maxIfName  = 15
)

// The refusal codes of TrustedInterfaces: why a list that the file has gives no trust.
const (
	TrustedUnreadable    = "unreadable"     // the file cannot be read (as speedconf's reasons)
	TrustedContinued     = "continued"      // the value goes on over more lines
	TrustedInlineComment = "inline_comment" // the value holds '#' or ';' (no inline comments)
	TrustedBadName       = "bad_name"       // a word is no interface name
	TrustedTooMany       = "too_many"       // more than maxTrusted names
	TrustedEmpty         = "empty"          // the key is there with no name
)

// TrustedInterfaces reads [web] trusted_interfaces: names separated by commas or spaces. A
// missing file or key gives no list and no code; a key that is there and cannot be taken gives
// no list and one of the Trusted* codes (fail closed: only the loopback is trusted), which the
// daemon writes as one warning line.
func TrustedInterfaces(src Source) ([]string, string) {
	f, state, _ := openConf(src)
	switch {
	case state == StateMissing:
		return nil, ""
	case f == nil || state != StateOK:
		return nil, TrustedUnreadable
	}
	defer func() { _ = f.Close() }()
	value, found, code := scanKey(io.LimitReader(f, maxFileBytes), webSection, trustedKey)
	if code != "" || !found {
		return nil, code
	}
	return ParseTrusted(value)
}

// scanKey finds the last value of a key in a section: found false when it is absent; a code
// when a line is too long or the value goes on over an indented line.
func scanKey(r io.Reader, sect, key string) (string, bool, string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxLineBytes)
	section, value, found, open := "", "", false, false
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';':
			continue
		case open && line[0] != trimmed[0]:
			return "", false, TrustedContinued
		case trimmed[0] == '[' && strings.HasSuffix(trimmed, "]"):
			section, open = strings.TrimSpace(trimmed[1:len(trimmed)-1]), false
			continue
		}
		open = false
		at := strings.IndexAny(trimmed, "=:")
		if section == sect && at > 0 && strings.ToLower(strings.TrimSpace(trimmed[:at])) == key {
			value, found, open = strings.TrimSpace(trimmed[at+1:]), true, true
		}
	}
	if sc.Err() != nil {
		return "", false, TrustedUnreadable
	}
	return value, found, ""
}

// ParseTrusted splits a value into interface names; nil and a Trusted* code when it holds an
// inline comment, no name, more than maxTrusted names or a word that is no interface name.
func ParseTrusted(value string) ([]string, string) {
	if strings.ContainsAny(value, "#;") {
		return nil, TrustedInlineComment
	}
	names := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	switch {
	case len(names) == 0:
		return nil, TrustedEmpty
	case len(names) > maxTrusted:
		return nil, TrustedTooMany
	}
	for _, n := range names {
		if !ifName(n) {
			return nil, TrustedBadName
		}
	}
	return names, ""
}

// ifName: 1..15 bytes of letters, digits, '.', '-' and '_' (the kernel's dev_valid_name
// forbids '/', ':' and white space; this is stricter).
func ifName(n string) bool {
	if n == "" || len(n) > maxIfName || n == "." || n == ".." {
		return false
	}
	for _, c := range []byte(n) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}
