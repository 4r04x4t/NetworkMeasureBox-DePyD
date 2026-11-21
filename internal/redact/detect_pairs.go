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
		start, end, far := pairValue(r, i+1, toEOL, isAuthorization(pr.name), &ends)
		if end > start {
			spans = append(spans, span{start: start, end: end, kind: kind, until: far})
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
	s, k, ok := pr.bounds(r, k)
	if !ok {
		return pair{}, false
	}
	pr.name, pr.marked = ownText(buf, r[s:k], pr.quoted)
	if pr.marked {
		pr.tail = r[s+bytes.LastIndexByte(r[s:k], opaqueByte)+1 : k]
	}
	if !pr.quoted && !pr.marked && afterSchemeUserinfo(r, s, i) {
		return pair{}, false
	}
	return pr, len(pr.name) > 0
}

// bounds returns the bounds of the name's text that ends at k: a quoted name without its
// quotes, or the run of name characters and markers before k. It notes where the name starts.
func (pr *pair) bounds(r []byte, k int) (int, int, bool) {
	if k > 0 && (r[k-1] == '"' || r[k-1] == '\'') {
		k--
		s := bytes.LastIndexByte(r[:k], r[k])
		if s < 0 {
			return 0, 0, false
		}
		pr.nameStart, pr.quoted = s, true
		return s + 1, k, true
	}
	s := k
	for s > 0 && (isNameChar(r[s-1]) || r[s-1] == opaqueByte) {
		s--
	}
	pr.nameStart = s
	return s, k, true
}

// afterSchemeUserinfo reports a user:password@ right after scheme://, in the one form that
// findUserinfo masks: a scheme character before "://" and an '@' after the delimiter in the
// authority. Everywhere else the pair is a pair: after "://" without a scheme the userinfo rule
// masks nothing, and a name that was read back through a marker does not start after "://" for
// the reading without markers (f8d9099), which masks its value to the token's end. A name=value
// or a name: without '@' is masked as any other pair; a host:port keeps its port because a host
// name is not a secret name.
func afterSchemeUserinfo(r []byte, s, delim int) bool {
	return r[delim] == ':' && s >= 4 && bytes.Equal(r[s-3:s], []byte("://")) && isSchemeChar(r[s-4]) &&
		lastAt(r[s:]) > delim-s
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
// value a leading scheme word (Bearer, Basic) is taken with the token after it. Also returned:
// how far the value's rule runs (span.until).
func pairValue(r []byte, at int, toEOL, auth bool, ends *termCache) (int, int, until) {
	for at < len(r) && (r[at] == ' ' || r[at] == '\t') {
		at++
	}
	if at < len(r) && (r[at] == '"' || r[at] == '\'') {
		end := quotedEnd(r, at+1, r[at])
		if end == len(r) {
			return at + 1, end, untilLine
		}
		return at + 1, end, untilToken
	}
	if toEOL {
		end := at
		for end < len(r) && r[end] != '\n' {
			end++
		}
		return at, end, untilLine
	}
	end := ends.get(r, at, valueEnd)
	if auth && end < len(r) && r[end] == ' ' && isWord(r[at:end]) {
		end = ends.get(r, end+1, valueEnd)
	}
	return at, end, untilSpace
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

// quotedEnd finds the closing quote (a backslash escapes the byte after it, but never a line
// feed: a value does not take the line's end with it, or the next line would stand on this
// line of the output); without one, the line's end (fails closed).
func quotedEnd(r []byte, at int, q byte) int {
	for at < len(r) {
		switch r[at] {
		case '\\':
			if at+1 < len(r) && r[at+1] != '\n' {
				at++
			}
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
			spans = append(spans, span{start: start, end: end, kind: KindSecret, until: untilSpace})
		}
	}
	return spans
}
