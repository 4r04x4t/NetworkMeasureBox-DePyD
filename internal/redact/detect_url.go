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
		if i == 0 || !isLetter(r[i-1]) && !isDigit(r[i-1]) {
			continue
		}
		at := lastAt(r[from:])
		if at > 0 {
			spans = append(spans, span{start: from, end: from + at, kind: KindSecret})
		}
	}
}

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
// short exact names included (4.4 point 3).
func findQuery(spans []span, r []byte) []span {
	var ends termCache
	for i, c := range r {
		if c != '?' && c != '&' {
			continue
		}
		j := queryNameEnd(r, i+1)
		if j == i+1 || j >= len(r) || r[j] != '=' {
			continue
		}
		name := r[i+1 : j]
		if classifyName(name) != nameSecret && !isShortName(name) {
			continue
		}
		if end := ends.get(r, j+1, queryValueEnd); end > j+1 {
			spans = append(spans, span{start: j + 1, end: end, kind: KindSecret})
		}
	}
	return spans
}

// queryNameEnd returns the end of the parameter name that starts at at: the next '=', or where
// the parameter or the token ends. A name may hold any other byte ("user[token]", "token!"):
// net/url reads it as the name, and the matcher looks for the secret names inside it. A name
// longer than the matcher's limit is not followed further.
func queryNameEnd(r []byte, at int) int {
	for end := min(len(r), at+maxName+1); at < end; at++ {
		c := r[at]
		if c == '=' || c == '&' || c == '#' || isSpace(c) || c == '"' || c == '\'' || c == '<' || c == '>' {
			break
		}
	}
	return at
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
