package redact

import "bytes"

// WireGuard keys (4.4 point 6): 43 base64 characters, the last one of the set that makes
// exactly 32 bytes, and '='.
const (
	wgKeyChars = 43
	wgLastSet  = "AEIMQUYcgkosw048"
)

// findWireGuard masks WireGuard keys: after a public-key label (PublicKey =, public key:, peer:)
// as personal, every other one (labelled private or preshared, or bare as in wg show dump) as
// secret, the safe side.
func findWireGuard(spans []span, r []byte) []span {
	for p := wgKeyChars; p < len(r); p++ {
		if r[p] != '=' || !isWGKey(r, p) {
			continue
		}
		start := p - wgKeyChars
		kind := KindSecret
		if publicLabel(r[:start]) {
			kind = KindPersonal
		}
		spans = append(spans, span{start: start, end: p + 1, kind: kind})
	}
	return spans
}

func isWGKey(r []byte, p int) bool {
	start := p - wgKeyChars
	if p+1 < len(r) && isBase64Char(r[p+1]) || start > 0 && isB64(r[start-1]) {
		return false
	}
	if bytes.IndexByte([]byte(wgLastSet), r[p-1]) < 0 {
		return false
	}
	for _, c := range r[start:p] {
		if !isB64(c) {
			return false
		}
	}
	return true
}

// publicLabel reports whether the text before a key ends with a public-key label.
func publicLabel(pre []byte) bool {
	pre = bytes.TrimRight(pre, " \t")
	if len(pre) == 0 || (pre[len(pre)-1] != '=' && pre[len(pre)-1] != ':') {
		return false
	}
	pre = bytes.TrimRight(pre[:len(pre)-1], " \t")
	for _, l := range []string{"publickey", "public key", "peer"} {
		if len(pre) >= len(l) && bytes.EqualFold(pre[len(pre)-len(l):], []byte(l)) {
			return true
		}
	}
	return false
}

// isB64 is a base64 character other than the padding.
func isB64(c byte) bool { return isAlnum(c) || c == '+' || c == '/' }
