package format

import (
	"crypto/ed25519"
	"sort"
	"strconv"
	"strings"
)

// Canonical is the stored form of an accepted theme, written by the parent from checked values
// (F-04.md 1.3 layout: members sorted, two-space indentation, LF, final newline). No byte of
// the file it came from is copied: every value is re-written from the theme.
func Canonical(t *Theme) []byte {
	names := TokenNames()
	order := make([]int, NumTokens)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return names[order[a]] < names[order[b]] })
	var b strings.Builder
	b.WriteString("{\n  \"colors\": {\n")
	for k, i := range order {
		b.WriteString("    \"" + names[i] + "\": \"" + t.Colors[i].Hex() + "\"")
		if k < NumTokens-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("  },\n  \"format\": \"" + ThemeFormat + "\",\n  \"id\": \"" + t.ID + "\",\n")
	if id := LicenceID(t.Licence); id != "" {
		b.WriteString("  \"licence\": \"" + id + "\",\n")
	}
	b.WriteString("  \"name\": \"" + t.Name + "\",\n  \"tokens\": " + strconv.Itoa(TokensVersion) + ",\n")
	b.WriteString("  \"version\": \"" + t.Version + "\"\n}\n")
	return []byte(b.String())
}

// Signatures (addendum P-09s 3): Ed25519 over a domain prefix and the file's exact bytes, with
// the add-on key (never the update key). The domain keeps an update signature from being
// replayed as an add-on signature and a signature of one kind from passing for another.

// SigSize is the length of a detached signature file.
const SigSize = ed25519.SignatureSize

// SignedMessage is what an add-on signature covers.
func SignedMessage(kind Kind, file []byte) []byte {
	msg := make([]byte, 0, len(file)+32)
	msg = append(msg, "nmb-addon/1\n"+string(kind)+"\n"...)
	return append(msg, file...)
}

// VerifySignature: sig is a valid signature of file as kind under one of keys. Pure crypto over
// bytes; nothing is parsed.
func VerifySignature(keys []ed25519.PublicKey, kind Kind, file, sig []byte) bool {
	if len(sig) != SigSize {
		return false
	}
	msg := SignedMessage(kind, file)
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, msg, sig) {
			return true
		}
	}
	return false
}
