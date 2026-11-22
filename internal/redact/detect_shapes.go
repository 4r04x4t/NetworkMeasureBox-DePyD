package redact

import "bytes"

// Block shapes in discard mode (4.4 point 6).
const (
	pemBeginPrefix = "-----BEGIN "
	pemEndPrefix   = "-----END "
	pemDashes      = "-----"
	maxPEMLabel    = 64
	openVPNLabel   = "OpenVPN Static key V1"
	privateKey     = "PRIVATE KEY"
)

// findBlocks finds PEM private key blocks and OpenVPN static key blocks: the span runs from the
// BEGIN line to the matching END line, or to the region's end (open: discard mode continues).
// The lines are found in the view r; the END line's label is compared in the text itself, as
// skipDiscard compares it on a later line (two different markers are the same bytes in the view).
func findBlocks(spans []span, text, r []byte) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte(pemBeginPrefix))
		if i < 0 {
			return spans
		}
		i += from
		from = i + len(pemBeginPrefix)
		label, ok := blockLabel(r[from:])
		if !ok {
			continue
		}
		after := from + len(label) + len(pemDashes)
		s := span{start: i, kind: KindSecret, rep: repDiscard, labelStart: from, labelEnd: from + len(label)}
		if end := pemEnd(text[after:], text[from:from+len(label)]); end >= 0 {
			s.end = after + end
		} else {
			s.end, s.open = len(r), true
		}
		spans = append(spans, s)
		from = s.end
	}
}

// blockLabel reads "<label>-----" and accepts the labels of private keys and static keys.
func blockLabel(a []byte) ([]byte, bool) {
	n := bytes.Index(a[:min(len(a), maxPEMLabel+len(pemDashes))], []byte(pemDashes))
	if n <= 0 {
		return nil, false
	}
	label := a[:n]
	private := bytes.Equal(label, []byte(privateKey)) || bytes.HasSuffix(label, []byte(" "+privateKey))
	return label, private || bytes.Equal(label, []byte(openVPNLabel))
}

// pemEnd returns the offset just after "-----END <label>-----" in a, or -1.
func pemEnd(a, label []byte) int {
	for from := 0; ; {
		i := bytes.Index(a[from:], []byte(pemEndPrefix))
		if i < 0 {
			return -1
		}
		i += from + len(pemEndPrefix)
		from = i
		if bytes.HasPrefix(a[i:], label) && bytes.HasPrefix(a[i+len(label):], []byte(pemDashes)) {
			return i + len(label) + len(pemDashes)
		}
	}
}

// shape is one token shape with a literal prefix (4.4 point 6, privscan's list).
type shape struct {
	prefix []byte
	set    func(byte) bool
	min    int
	kind   Kind
}

func isUpperDigit(c byte) bool    { return isDigit(c) || (c >= 'A' && c <= 'Z') }
func isWordChar(c byte) bool      { return isAlnum(c) || c == '_' }
func isTokenDashChar(c byte) bool { return isAlnum(c) || c == '-' }

// shapeTable is the constant table of the shapes (never written after).
var shapeTable = shapes()

func shapes() []shape {
	return []shape{
		{[]byte("AGE-SECRET-KEY-1"), isUpperDigit, 50, KindSecret},
		{[]byte("ghp_"), isAlnum, 36, KindSecret}, {[]byte("gho_"), isAlnum, 36, KindSecret},
		{[]byte("ghu_"), isAlnum, 36, KindSecret}, {[]byte("ghs_"), isAlnum, 36, KindSecret},
		{[]byte("ghr_"), isAlnum, 36, KindSecret},
		{[]byte("github_pat_"), isWordChar, 22, KindSecret},
		{[]byte("glpat-"), isTokenChar, 20, KindSecret},
		{[]byte("xoxa-"), isTokenDashChar, 10, KindSecret}, {[]byte("xoxb-"), isTokenDashChar, 10, KindSecret},
		{[]byte("xoxp-"), isTokenDashChar, 10, KindSecret}, {[]byte("xoxr-"), isTokenDashChar, 10, KindSecret},
		{[]byte("xoxs-"), isTokenDashChar, 10, KindSecret},
		{[]byte("AKIA"), isUpperDigit, 16, KindSecret},
		{[]byte("AIza"), isTokenChar, 35, KindSecret},
		{[]byte("tskey-"), isTokenDashChar, 16, KindSecret},
	}
}

// findShapes finds the token shapes of the table, sk- keys, JSON Web Tokens, SSH public keys and
// Telegram bot tokens.
func findShapes(spans []span, r []byte) []span {
	for _, sh := range shapeTable {
		spans = findPrefixed(spans, r, sh)
	}
	spans = findSK(spans, r)
	spans = findJWT(spans, r)
	spans = findSSH(spans, r)
	return findBotToken(spans, r)
}

func findPrefixed(spans []span, r []byte, sh shape) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], sh.prefix)
		if i < 0 {
			return spans
		}
		i += from
		from = i + len(sh.prefix)
		if i > 0 && isWordChar(r[i-1]) {
			continue
		}
		end := run(r, from, sh.set)
		if end-from >= sh.min {
			spans = append(spans, span{start: i, end: end, kind: sh.kind})
			from = end
		}
	}
}

// run returns the end of the run of bytes in set starting at at.
func run(r []byte, at int, set func(byte) bool) int {
	for at < len(r) && set(r[at]) {
		at++
	}
	return at
}

const minSKLen = 20

// findSK finds sk- API keys: at least 20 characters with a digit, not inside a longer token.
func findSK(spans []span, r []byte) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte("sk-"))
		if i < 0 {
			return spans
		}
		i += from
		from = i + 3
		if i > 0 && isTokenChar(r[i-1]) {
			continue
		}
		end := run(r, from, isTokenChar)
		if end-i >= minSKLen && bytes.ContainsAny(r[from:end], "0123456789") {
			spans = append(spans, span{start: i, end: end, kind: KindSecret})
			from = end
		}
	}
}

const minJWTPart = 10

// findJWT finds eyJ….eyJ….… (three base64url parts; RFC 7519).
func findJWT(spans []span, r []byte) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte("eyJ"))
		if i < 0 {
			return spans
		}
		i += from
		from = i + 3
		if i > 0 && isWordChar(r[i-1]) {
			continue
		}
		end, ok := jwtEnd(r, i)
		if ok {
			spans = append(spans, span{start: i, end: end, kind: KindSecret})
			from = end
		}
	}
}

func jwtEnd(r []byte, at int) (int, bool) {
	for part := 0; part < 3; part++ {
		if part > 0 {
			if at >= len(r) || r[at] != '.' {
				return 0, false
			}
			at++
		}
		if part < 2 && !bytes.HasPrefix(r[at:], []byte("eyJ")) {
			return 0, false
		}
		end := run(r, at, isTokenChar)
		if end-at < minJWTPart+boolInt(part < 2)*3 {
			return 0, false
		}
		at = end
	}
	return at, true
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

const minSSHBlob = 44 // "AAAA" and 40 base64 characters

// findSSH finds SSH public keys; the key blob (not its type) is masked as personal.
func findSSH(spans []span, r []byte) []span {
	for _, t := range []string{"ssh-ed25519 ", "ssh-rsa ", "ecdsa-sha2-nistp"} {
		spans = findSSHType(spans, r, t)
	}
	return spans
}

func findSSHType(spans []span, r []byte, t string) []span {
	for from := 0; ; {
		i := bytes.Index(r[from:], []byte(t))
		if i < 0 {
			return spans
		}
		at := i + from + len(t)
		from = at
		if t == "ecdsa-sha2-nistp" {
			at = run(r, at, isDigit)
			if at >= len(r) || r[at] != ' ' {
				continue
			}
			at++
		}
		if end := run(r, at, isBase64Char); bytes.HasPrefix(r[at:], []byte("AAAA")) && end-at >= minSSHBlob {
			spans = append(spans, span{start: at, end: end, kind: KindPersonal})
		}
	}
}

func isBase64Char(c byte) bool { return isAlnum(c) || c == '+' || c == '/' || c == '=' }

// Telegram bot token: 8-10 digits, ':', 35 token characters, bounded as privscan bounds it.
const (
	botIDMin  = 8
	botIDMax  = 10
	botSecret = 35
)

// findBotToken finds Telegram bot tokens (kind chat until Q-1).
func findBotToken(spans []span, r []byte) []span {
	for i, c := range r {
		if c != ':' {
			continue
		}
		s := i
		for s > 0 && isDigit(r[s-1]) && i-s < botIDMax+1 {
			s--
		}
		n := i - s
		if n < botIDMin || n > botIDMax || (s > 0 && isDigit(r[s-1])) {
			continue
		}
		end := run(r, i+1, isTokenChar)
		if end-(i+1) == botSecret {
			spans = append(spans, span{start: s, end: end, kind: KindChat})
		}
	}
	return spans
}
