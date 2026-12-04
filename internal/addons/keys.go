//go:build !router

// Package addons holds what every add-on kind shares: the add-on public keys (addendum P-09s 3).
package addons

import (
	"crypto/ed25519"
	"encoding/hex"
)

// addonKeys are the add-on public keys, hex: a key of its own, never the update key (P-09s Q2),
// so that a leaked add-on key cannot sign firmware. Both slots stay empty until the owner has
// made the key pair and keeps the private key offline (P-09s B-10); until then a signed file is
// refused with no_addon_key and every installed theme is "not signed".
func addonKeys() [2]string {
	return [2]string{
		"", // slot 1: the owner's add-on key
		"", // slot 2: empty, for a key change
	}
}

// Keys are the add-on keys set in this build.
func Keys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, h := range addonKeys() {
		if b, err := hex.DecodeString(h); err == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, ed25519.PublicKey(b))
		}
	}
	return out
}
