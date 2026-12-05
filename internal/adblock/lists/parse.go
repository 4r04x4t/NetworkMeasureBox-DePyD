//go:build !router

package lists

import (
	"bufio"
	"bytes"
	"net/netip"
	"slices"
	"strings"
)

// MaxNames is the compiled set's bound (brief N-12 4.6, 6.4).
const MaxNames = 1_000_000

const maxLine = 4096

// Parse reads a list body: hosts lines (0.0.0.0, 127.0.0.1, ::, ::1 and one or more names), bare
// names and "||name^" without options; "#" and "!" comments; anything else skipped and counted.
func Parse(body []byte, add func(string) bool) (skipped int) {
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, maxLine), maxLine)
	sc.Split(scanLines)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "!") {
			continue
		}
		names, ok := lineNames(f)
		if !ok {
			skipped++
			continue
		}
		bad, more := addAll(names, add)
		skipped += bad
		if !more {
			return skipped
		}
	}
	return skipped
}

// lineNames is the names of one line's fields: a hosts line, "||name^" or a bare name.
func lineNames(f []string) ([]string, bool) {
	switch {
	case f[0] == "0.0.0.0" || f[0] == "127.0.0.1" || f[0] == "::" || f[0] == "::1":
		return f[1:], true
	case len(f) == 1 && strings.HasPrefix(f[0], "||") && strings.HasSuffix(f[0], "^"):
		return []string{strings.TrimSuffix(strings.TrimPrefix(f[0], "||"), "^")}, true
	}
	return f, len(f) == 1
}

func addAll(names []string, add func(string) bool) (bad int, more bool) {
	for _, n := range names {
		n = strings.ToLower(strings.TrimSuffix(n, "."))
		if !Name(n) {
			bad++
			continue
		}
		if !add(n) {
			return bad, false
		}
	}
	return bad, true
}

// scanLines is bufio.ScanLines that skips an over-long line instead of stopping.
func scanLines(data []byte, atEOF bool) (int, []byte, error) {
	adv, tok, err := bufio.ScanLines(data, atEOF)
	if adv == 0 && tok == nil && len(data) >= maxLine {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return len(data), nil, nil
		}
		return i + 1, []byte{}, nil
	}
	return adv, tok, err
}

// Name is a list entry: 1..253 bytes, at least two labels of 1..63 letters, digits, "-" and "_",
// not an IP literal, not localhost, local or broadcasthost.
func Name(n string) bool {
	if n == "" || len(n) > 253 || n == "localhost" || n == "local" || n == "broadcasthost" || n == "localhost.localdomain" {
		return false
	}
	if _, err := netip.ParseAddr(n); err == nil {
		return false
	}
	labels := strings.Split(n, ".")
	return len(labels) >= 2 && !slices.ContainsFunc(labels, badLabel)
}

func badLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return true
	}
	return strings.IndexFunc(l, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	}) >= 0
}
