package redact

import "bytes"

// findEmails masks e-mail addresses (4.4 point 7): a local part, '@', and a domain that holds a
// dot followed by at least two letters.
func findEmails(spans []span, r []byte) []span {
	for i, c := range r {
		if c != '@' {
			continue
		}
		s := i
		for s > 0 && isLocalChar(r[s-1]) {
			s--
		}
		end := run(r, i+1, isDomainChar)
		for end > i+1 && (r[end-1] == '.' || r[end-1] == '-') {
			end--
		}
		if s < i && hasTLD(r[i+1:end]) && !inUserinfo(r, s, i) {
			spans = append(spans, span{start: s, end: end, kind: KindEmail})
		}
	}
	return spans
}

func isLocalChar(c byte) bool {
	return isAlnum(c) || c == '.' || c == '_' || c == '%' || c == '+' || c == '-'
}

func isDomainChar(c byte) bool { return isAlnum(c) || c == '.' || c == '-' }

// hasTLD: some dot after the first byte is followed by two letters.
func hasTLD(d []byte) bool {
	for j := 1; j+2 < len(d); j++ {
		if d[j] == '.' && isLetter(d[j+1]) && isLetter(d[j+2]) {
			return true
		}
	}
	return false
}

// inUserinfo reports whether the local part r[s:at] before the '@' at at is userinfo that
// findUserinfo masks: it stands in the authority after "scheme://" in the same token, and no
// userinfo reaches up to at or past it (user:pass@host is URL userinfo, rule 2, not an e-mail
// address). Everywhere else in a URL (after "://" without a scheme, in the path, the
// query, the fragment) an e-mail address is one. A marker ends the token as its brackets do.
func inUserinfo(r []byte, s, at int) bool {
	t := s
	for t > 0 && !isSpace(r[t-1]) && !isSeparator(r[t-1]) && r[t-1] != opaqueByte {
		t--
	}
	for from := t; ; {
		i := bytes.Index(r[from:s], []byte("://"))
		if i < 0 {
			return false
		}
		i += from
		from = i + 3
		if i > 0 && isSchemeChar(r[i-1]) && from+lastAt(r[from:]) >= at {
			return true
		}
	}
}
