// Package wgkey is the WireGuard key type of brief N-13 4.2: X25519 private keys made with
// crypto/ecdh and clamped as RFC 7748 section 5 (as `wg genkey`), preshared keys of 32 random
// bytes, and the 44-character base64 text form of wg(8). A Key never prints its bytes: every
// formatting and marshalling path gives [REDACTED_SECRET]; only Reveal gives the text.
package wgkey

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// Len is the length of a key in bytes; TextLen of its text form.
const (
	Len     = 32
	TextLen = 44
)

// Redacted is what every formatting path of a Key gives.
const Redacted = "[REDACTED_SECRET]"

// ErrInvalid is the error of a key text that is not 44 characters of standard base64 for 32 bytes.
var ErrInvalid = errors.New("wgkey: not a WireGuard key")

// Key is a private, public or preshared key. The zero Key is "no key".
type Key [Len]byte

// Generate makes a clamped X25519 private key (crypto/rand never fails; it crashes instead).
func Generate() Key {
	pk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		panic("wgkey: " + err.Error())
	}
	var k Key
	copy(k[:], pk.Bytes())
	return k.clamp()
}

// GeneratePSK makes a preshared key: 32 random bytes, not clamped (as `wg genpsk`).
func GeneratePSK() Key {
	var k Key
	_, _ = rand.Read(k[:]) // never fails (Go 1.24+): it crashes instead
	return k
}

func (k Key) clamp() Key {
	k[0] &= 248
	k[31] &= 127
	k[31] |= 64
	return k
}

// Public is the public key of the private key k (clamped first, as the kernel does).
func (k Key) Public() Key {
	c := k.clamp()
	pk, err := ecdh.X25519().NewPrivateKey(c[:])
	if err != nil { // only for a wrong length, which a Key cannot have
		panic("wgkey: " + err.Error())
	}
	var p Key
	copy(p[:], pk.PublicKey().Bytes())
	return p
}

// IsZero reports the zero Key.
func (k Key) IsZero() bool { return k == Key{} }

// Parse reads the text form: exactly 44 characters of standard base64 with its padding.
func Parse(s string) (Key, error) {
	var k Key
	if len(s) != TextLen || s[TextLen-1] != '=' || s[TextLen-2] == '=' {
		return k, ErrInvalid
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != Len {
		return k, ErrInvalid
	}
	copy(k[:], b)
	return k, nil
}

// Reveal is the text form. It is called only where the key is meant to leave: the client
// profile, the service's own register file, and a public key in the status.
func (k Key) Reveal() string { return base64.StdEncoding.EncodeToString(k[:]) }

// String redacts.
func (k Key) String() string { return Redacted }

// GoString redacts.
func (k Key) GoString() string { return Redacted }

// Format redacts every verb.
func (k Key) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(Redacted)) }

// MarshalText redacts (JSON too).
func (k Key) MarshalText() ([]byte, error) { return []byte(Redacted), nil }

// UnmarshalText refuses: a key is read only by Parse.
func (k *Key) UnmarshalText(_ []byte) error {
	return errors.New("wgkey: a key is never read from text this way")
}
