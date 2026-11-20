package redact

import "bytes"

// pair is one name=value or name: value found in the text.
type pair struct {
	name      []byte // the name's own text (ownText)
	marked    bool   // a marker stood in the name
	tail      []byte // marked: the name's text after its last marker
	nameStart int
	quoted    bool // the name was quoted ("name": ...)
	delim     int
}

// findPairs masks the value of name=value, name: value and "name": "value" when the matcher
// calls the name secret or personal (4.4 point 5), and the value of a header-like line whose
// name is one of the short exact names or a cookie header (4.1 point 2).
func findPairs(spans []span, r []byte, lineStart bool) []span {
	var ends termCache
	var buf [maxName]byte
	for i, c := range r {
		if c != '=' && c != ':' {
			continue
		}
		pr, ok := pairAt(r, i, &buf)
		if !ok {
			continue
		}
		kind, toEOL := pairKind(r, pr, lineStart)
		if kind == 0 {
			continue
		}
		start, end := pairValue(r, i+1, toEOL, isAuthorization(pr.name), &ends)
		if end > start {
			spans = append(spans, span{start: start, end: end, kind: kind})
		}
	}
	return findBearer(spans, r)
}

// pairAt reads the name before the delimiter at i. A marker may stand in the name; the name is
// then its own text, in buf.
func pairAt(r []byte, i int, buf *[maxName]byte) (pair, bool) {
	if r[i] == ':' && bytes.HasPrefix(r[i+1:], []byte("//")) {
		return pair{}, false
	}
	k := i
	for k > 0 && (r[k-1] == ' ' || r[k-1] == '\t') {
		k--
	}
	pr := pair{delim: i}
	s := k
	if k > 0 && (r[k-1] == '"' || r[k-1] == '\'') {
		k--
		s = bytes.LastIndexByte(r[:k], r[k])
		if s < 0 {
			return pair{}, false
		}
		pr.nameStart, pr.quoted = s, true
		s++
	} else {
		for s > 0 && (isNameChar(r[s-1]) || r[s-1] == opaqueByte) {
			s--
		}
		if afterSchemeUserinfo(r, s, i) {
			return pair{}, false
		}
		pr.nameStart = s
	}
	pr.name, pr.marked = ownText(buf, r[s:k], pr.quoted)
	if pr.marked {
		pr.tail = r[s+bytes.LastIndexByte(r[s:k], opaqueByte)+1 : k]
	}
	return pr, len(pr.name) > 0
}

// afterSchemeUserinfo reports a user:password@ right after scheme:// (findUserinfo masks it).
// A name=value or a name: without '@' there is masked as any other pair; a host:port keeps its
// port because a host name is not a secret name.
func afterSchemeUserinfo(r []byte, s, delim int) bool {
	return r[delim] == ':' && s >= 3 && bytes.Equal(r[s-3:s], []byte("://")) && lastAt(r[s:]) > delim-s
}

// pairKind decides the kind of the value (0: not masked) and whether it runs to the line's end.
func pairKind(r []byte, pr pair, lineStart bool) (Kind, bool) {
	header := !pr.quoted && r[pr.delim] == ':' &&
		((pr.nameStart == 0 && lineStart) || (pr.nameStart > 0 && r[pr.nameStart-1] == '\n'))
	cookie := isCookie(pr.name)
	switch pr.class() {
	case nameSecret:
		return KindSecret, header || (cookie && !pr.quoted)
	case namePersonal:
		return KindPersonal, header
	}
	if header && isShortName(pr.name) {
		return KindSecret, true
	}
	return 0, false
}

// class judges the name. One with a marker in it is judged on its own text, and where that is
// plain also on the text after the last marker, which alone can be an anchored name
// ("1[MAC-01]user": "1user" is none, "user" is one).
func (pr *pair) class() nameClass {
	c := classify(pr.name, pr.marked)
	if c == namePlain && pr.marked {
		return classify(pr.tail, true)
	}
	return c
}

func isCookie(name []byte) bool { return containsFold(name, "cookie") }

func isAuthorization(name []byte) bool { return containsFold(name, "authorization") }

func containsFold(name []byte, word string) bool {
	var buf [maxName]byte
	n, ok := normName(&buf, name)
	return !ok || bytes.Contains(n, []byte(word))
}

// pairValue returns the value's bytes after the delimiter: a quoted string to its closing
// quote, the rest of the line, or a token up to white space or , ; &. For an authorization
// value a leading scheme word (Bearer, Basic) is taken with the token after it.
func pairValue(r []byte, at int, toEOL, auth bool, ends *termCache) (int, int) {
	for at < len(r) && (r[at] == ' ' || r[at] == '\t') {
		at++
	}
	if at < len(r) && (r[at] == '"' || r[at] == '\'') {
		return at + 1, quotedEnd(r, at+1, r[at])
	}
	if toEOL {
		end := at
		for end < len(r) && r[end] != '\n' {
			end++
		}
		return at, end
	}
	end := ends.get(r, at, valueEnd)
	if auth && end < len(r) && r[end] == ' ' && isWord(r[at:end]) {
		end = ends.get(r, end+1, valueEnd)
	}
	return at, end
}

// termCache remembers the last terminator found from a start offset: no terminator lies in
// [from, end), so a later scan that starts inside that range ends at the same place. Repeated
// names (token=token=...) then cost one scan in total, not one per occurrence.
type termCache struct {
	from, end int
	valid     bool
}

func (c *termCache) get(r []byte, at int, scan func([]byte, int) int) int {
	if c.valid && at >= c.from && at <= c.end {
		return c.end
	}
	c.from, c.end, c.valid = at, scan(r, at), true
	return c.end
}

func valueEnd(r []byte, at int) int {
	for at < len(r) {
		c := r[at]
		if isSpace(c) || c == ',' || c == ';' || c == '&' {
			break
		}
		at++
	}
	return at
}

// quotedEnd finds the closing quote (a backslash escapes); without one, the line's end (fails
// closed).
func quotedEnd(r []byte, at int, q byte) int {
	for at < len(r) {
		switch r[at] {
		case '\\':
			at++
		case q, '\n':
			return at
		}
		at++
	}
	return len(r)
}

func isWord(b []byte) bool {
	for _, c := range b {
		if !isLetter(c) {
			return false
		}
	}
	return len(b) > 0
}

// findBearer masks the token after the word Bearer (4.4 point 5).
func findBearer(spans []span, r []byte) []span {
	for i := 0; i+len("bearer ") < len(r); i++ {
		if (r[i] != 'B' && r[i] != 'b') || !bytes.EqualFold(r[i:i+6], []byte("bearer")) || r[i+6] != ' ' {
			continue
		}
		if i > 0 && isTokenChar(r[i-1]) {
			continue
		}
		start := i + 7
		if end := valueEnd(r, start); end > start {
			spans = append(spans, span{start: start, end: end, kind: KindSecret})
		}
	}
	return spans
}
