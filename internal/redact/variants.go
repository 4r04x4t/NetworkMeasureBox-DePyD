package redact

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"html"
	"net/url"
	"strconv"
	"strings"
)

// variants returns the written forms of a needle value of brief 4.4 point 1, raw first,
// duplicates dropped. Each form is sanitized like the text it is matched in.
func variants(v string) []string {
	forms := []string{
		v,
		jsonMinimal(v),
		jsonHTML(v),
		unquote(strconv.Quote(v)),
		unquote(strconv.QuoteToASCII(v)),
		html.EscapeString(v),
		xmlText(v),
		percentAll(v, upperHex),
		percentAll(v, lowerHex),
		url.PathEscape(v),
		lowerPercent(url.PathEscape(v)),
		url.QueryEscape(v),
		lowerPercent(url.QueryEscape(v)),
	}
	out := make([]string, 0, len(forms))
	seen := make(map[string]bool, len(forms))
	for _, f := range forms {
		f = sanitizeString(f)
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func unquote(q string) string { return q[1 : len(q)-1] }

// jsonMinimal is RFC 8259 section 7's minimal escaping.
func jsonMinimal(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(lowerHex[c>>4])
			b.WriteByte(lowerHex[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// jsonHTML is encoding/json's default form (HTML escaping on).
func jsonHTML(v string) string {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	return unquote(string(b))
}

func xmlText(v string) string {
	var b bytes.Buffer
	if err := xml.EscapeText(&b, []byte(v)); err != nil {
		return v
	}
	return b.String()
}

const (
	upperHex = "0123456789ABCDEF"
	lowerHex = "0123456789abcdef"
)

// percentAll percent-encodes every byte outside RFC 3986's unreserved set.
func percentAll(v, hex string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if isUnreserved(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}

func isUnreserved(c byte) bool {
	return isAlnum(c) || c == '-' || c == '.' || c == '_' || c == '~'
}

func isAlnum(c byte) bool { return isDigit(c) || isLetter(c) }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) uint64 {
	switch {
	case isDigit(c):
		return uint64(c - '0')
	case c >= 'a' && c <= 'f':
		return uint64(c-'a') + 10
	}
	return uint64(c-'A') + 10
}

// lowerPercent writes the hex digits of every %XX escape in lower case.
func lowerPercent(v string) string {
	b := []byte(v)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			b[i+1], b[i+2] = lowerByte(b[i+1]), lowerByte(b[i+2])
		}
	}
	return string(b)
}

func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'F' {
		return c + 'a' - 'A'
	}
	return c
}
