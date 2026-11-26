package redact

import "bytes"

// findUserinfo masks the userinfo of scheme://user:pass@host (4.4 point 2; RFC 3986 3.2.1).
func findUserinfo(spans []span, r []byte) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte("://"))
		if i < 0 {
			return spans
		}
		i += from
		from = i + 3
		if i == 0 || !isSchemeChar(r[i-1]) {
			continue
		}
		at := lastAt(r[from:])
		if at > 0 {
			spans = append(spans, span{start: from, end: from + at, kind: KindSecret})
		}
	}
}

// isSchemeChar: a byte a scheme can end with (RFC 3986 3.1: ALPHA *( ALPHA / DIGIT / "+" / "-" / "." )).
func isSchemeChar(c byte) bool { return isAlnum(c) || c == '+' || c == '-' || c == '.' }

// lastAt returns the offset of the last '@' of the authority at the start of a, or -1.
func lastAt(a []byte) int {
	at := -1
	for i, c := range a {
		if c == '/' || c == '?' || c == '#' || isSpace(c) || (isSeparator(c) && c != '[' && c != ']') {
			break
		}
		if c == '@' {
			at = i
		}
	}
	return at
}

// findQuery masks the value of a query parameter whose name the matcher calls secret, the
// short exact names included (4.4 point 3). A name starts after '?' or '&' and runs to the '=';
// it may hold any byte but the ones that end a parameter or a token ("user[token]", "token!",
// "a/token"): net/url reads all of that as the name, and the matcher looks for the secret names
// inside it. A marker in a name is not part of its text (ownText). One pass: the earliest start still open holds every later one, so it decides for
// the substring names; a short name is the whole name after the nearest '?' or '&'.
func findQuery(spans []span, r []byte) []span {
	var ends termCache
	start := -1
	for i, c := range r {
		switch {
		case c == '=':
			if start >= 0 && start < i && secretParam(r, start, i) {
				spans = appendValue(spans, i+1, ends.get(r, i+1, queryValueEnd))
			}
			start = -1
		case c == '&' || (c == '?' && start < 0):
			start = i + 1
		case endsQueryName(c):
			start = -1
		}
	}
	return spans
}

// appendValue appends a secret span for a value that is not empty.
func appendValue(spans []span, start, end int) []span {
	if end > start {
		spans = append(spans, span{start: start, end: end, kind: KindSecret, until: untilSpace})
	}
	return spans
}

// endsQueryName: the bytes no parameter name runs through.
func endsQueryName(c byte) bool {
	return c == '#' || isSpace(c) || c == '"' || c == '\'' || c == '<' || c == '>'
}

const maxShortName = len("signature")

// secretParam decides for the name r[start:eq], whose first byte follows a '?' or '&'.
func secretParam(r []byte, start, eq int) bool {
	var buf [maxName]byte
	n, marked := ownText(&buf, r[start:eq], false)
	if classify(n, marked) == nameSecret {
		return true
	}
	k := len(n)
	for k > 0 && len(n)-k <= maxShortName && isLetter(n[k-1]) {
		k--
	}
	return (k == 0 || n[k-1] == '?') && isShortName(n[k:])
}

func queryValueEnd(r []byte, at int) int {
	for at < len(r) {
		c := r[at]
		if c == '&' || c == '#' || isSpace(c) || c == '"' || c == '\'' || c == '<' || c == '>' {
			break
		}
		at++
	}
	return at
}

func isNameChar(c byte) bool { return isAlnum(c) || c == '_' || c == '-' || c == '.' }

func isTokenChar(c byte) bool { return isAlnum(c) || c == '_' || c == '-' }

// findBotPath masks the token of a path segment bot<digits>:<token> (4.4 point 4; the Telegram
// Bot API form); the marker is that of the token's kind, chat until Q-1.
func findBotPath(spans []span, r []byte) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte("/bot"))
		if i < 0 {
			return spans
		}
		start := from + i + len("/bot")
		from = start
		j := start
		for j < len(r) && isDigit(r[j]) {
			j++
		}
		if j == start || j >= len(r) || r[j] != ':' {
			continue
		}
		k := j + 1
		for k < len(r) && isTokenChar(r[k]) {
			k++
		}
		if k > j+1 {
			spans = append(spans, span{start: start, end: k, kind: KindChat})
		}
	}
}
