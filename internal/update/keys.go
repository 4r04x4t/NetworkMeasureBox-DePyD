//go:build !router

package update

import (
	"crypto/ed25519"
	"encoding/hex"
)

// releaseKeys are the release public keys, hex (owner decision D1, 2026-12-04): one Ed25519 key
// made by the owner on the developer PC, and a second slot for a key change. Both stay empty
// until the owner has made the key (tools/release-sign -howto); until then every update is
// refused with "no release key". Only the public key is ever written here.
var releaseKeys = [2]string{
	"", // slot 1: the owner's release key
	"", // slot 2: empty, for a key change
}

// Keys are the release keys set in this build (none: ErrNoKey on every update).
func Keys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, h := range releaseKeys {
		if b, err := hex.DecodeString(h); err == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, ed25519.PublicKey(b))
		}
	}
	return out
}
