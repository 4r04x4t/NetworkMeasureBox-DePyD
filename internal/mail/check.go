// Package mail sends the box's reports by e-mail (package GAPS-5; Python's nmb/report/smtp.py):
// one multipart message (a text part, an HTML part and attachments) over SMTP with TLS only
// (STARTTLS or implicit TLS on port 465) and the server's certificate checked; a login only
// inside TLS. Every address and the subject are checked before anything is built: no line
// break, no control character, no second address, no display name, so no header can be added.
package mail

import (
	"errors"
	"net/mail"
	"strings"
	"unicode/utf8"
)

// Limits of the checked values.
const (
	MaxAddr       = 254 // RFC 5321 4.5.3.1.3 path
	MaxRecipients = 10  // smtp.to_addrs maxitems
	MaxSubject    = 200 // bytes, before encoding
	MaxHost       = 253
)

// Errors of the checks.
var (
	ErrAddr    = errors.New("mail: not a plain e-mail address")
	ErrSubject = errors.New("mail: the subject has a control character or is too long")
	ErrHost    = errors.New("mail: not a mail server name")
)

// CheckAddr takes one plain address "local@domain": printable ASCII only, no space, no line
// break, no display name, no comment, no route, no list.
func CheckAddr(s string) error {
	if s == "" || len(s) > MaxAddr || strings.ContainsAny(s, ",;:<>()[]\\\"") || !printableASCII(s) {
		return ErrAddr
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || len(local) > 64 || strings.Contains(domain, "@") || CheckHost(domain) != nil || !strings.Contains(domain, ".") {
		return ErrAddr
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return ErrAddr
	}
	return nil
}

// printableASCII is whether s has only the bytes 0x21..0x7e (no space, no control character).
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// ParseList reads a comma-separated list of 1..MaxRecipients plain addresses, without repeats.
func ParseList(s string) ([]string, error) {
	if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, ErrAddr
	}
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		a := strings.TrimSpace(part)
		if err := CheckAddr(a); err != nil {
			return nil, err
		}
		for _, o := range out {
			if strings.EqualFold(o, a) {
				return nil, ErrAddr
			}
		}
		out = append(out, a)
	}
	if len(out) == 0 || len(out) > MaxRecipients {
		return nil, ErrAddr
	}
	return out, nil
}

// CheckSubject takes valid UTF-8 of at most MaxSubject bytes without any control character
// (C0, DEL, C1, line and paragraph separators).
func CheckSubject(s string) error {
	if s == "" || len(s) > MaxSubject || !utf8.ValidString(s) {
		return ErrSubject
	}
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 {
			return ErrSubject
		}
	}
	return nil
}

// CheckHost takes a DNS name of letters, digits, '-' and '.' (labels 1..63); an IPv4 literal
// passes too (the TLS name check then needs the address in the certificate).
func CheckHost(s string) error {
	if s == "" || len(s) > MaxHost || s[0] == '.' || s[len(s)-1] == '.' || strings.Contains(s, "..") {
		return ErrHost
	}
	for label := range strings.SplitSeq(s, ".") {
		if !labelOK(label) {
			return ErrHost
		}
	}
	return nil
}

// labelOK is one DNS label: 1..63 letters, digits and '-', not at either end.
func labelOK(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
