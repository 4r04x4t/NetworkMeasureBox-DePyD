package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// The usign (OpenWrt signify) formats: every file is an "untrusted comment:" line and one base64
// line. Secret key: "Ed" "BK" rounds(4, big-endian) salt(16) checksum(8) keynum(8) key(64).
// Public key: "Ed" keynum(8) key(32). Signature: "Ed" keynum(8) sig(64). Only keys without a
// passphrase (rounds 0) are read here; a protected key is refused, never guessed.
const (
	pkAlg       = "Ed"
	kdfAlg      = "BK"
	keyNumLen   = 8
	saltLen     = 16
	checksumLen = 8
	secLen      = 2 + 2 + 4 + saltLen + checksumLen + keyNumLen + edPrivateKeySize
	pubLen      = 2 + keyNumLen + edPublicKeySize
	sigLen      = 2 + keyNumLen + edSignatureSize
	maxKeyFile  = 4096
	// The Ed25519 sizes of RFC 8032, written out so that package initialisation refers to no
	// other package (hermeticcheck's init rule); TestEd25519Sizes keeps them equal to crypto/ed25519's.
	edPrivateKeySize = 64
	edPublicKeySize  = 32
	edSignatureSize  = 64
)

// SecretKey is a usign secret key without passphrase.
type SecretKey struct {
	KeyNum [keyNumLen]byte
	Key    ed25519.PrivateKey
}

// PublicKey is a usign public key.
type PublicKey struct {
	KeyNum [keyNumLen]byte
	Key    ed25519.PublicKey
}

// decodeFile returns the base64 payload of a usign file with the wanted length.
func decodeFile(data []byte, want int) ([]byte, error) {
	if len(data) > maxKeyFile {
		return nil, errors.New("file too large for a usign file")
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "untrusted comment: ") {
		return nil, errors.New("not a usign file: want a comment line and one base64 line")
	}
	raw, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil {
		return nil, fmt.Errorf("usign base64: %w", err)
	}
	if len(raw) != want || string(raw[:2]) != pkAlg {
		return nil, fmt.Errorf("usign payload: %d bytes, want %d with algorithm Ed", len(raw), want)
	}
	return raw, nil
}

func encodeFile(comment string, raw []byte) []byte {
	return []byte("untrusted comment: " + comment + "\n" + base64.StdEncoding.EncodeToString(raw) + "\n")
}

// ParseSecretKey reads a usign secret key file.
func ParseSecretKey(data []byte) (SecretKey, error) {
	raw, err := decodeFile(data, secLen)
	if err != nil {
		return SecretKey{}, err
	}
	if string(raw[2:4]) != kdfAlg {
		return SecretKey{}, errors.New("usign secret key: unknown kdf")
	}
	if binary.BigEndian.Uint32(raw[4:8]) != 0 {
		return SecretKey{}, errors.New("usign secret key has a passphrase; not supported here")
	}
	off := 8 + saltLen
	sum := raw[off : off+checksumLen]
	var k SecretKey
	copy(k.KeyNum[:], raw[off+checksumLen:off+checksumLen+keyNumLen])
	k.Key = ed25519.PrivateKey(bytes.Clone(raw[off+checksumLen+keyNumLen:]))
	h := sha512.Sum512(k.Key)
	if !bytes.Equal(h[:checksumLen], sum) {
		return SecretKey{}, errors.New("usign secret key: checksum does not match")
	}
	return k, nil
}

// Marshal writes the key in the usign secret key format (rounds 0, zero salt). Used by the tests.
func (k SecretKey) Marshal(comment string) []byte {
	raw := make([]byte, 0, secLen)
	raw = append(raw, pkAlg...)
	raw = append(raw, kdfAlg...)
	raw = binary.BigEndian.AppendUint32(raw, 0)
	raw = append(raw, make([]byte, saltLen)...)
	h := sha512.Sum512(k.Key)
	raw = append(raw, h[:checksumLen]...)
	raw = append(raw, k.KeyNum[:]...)
	raw = append(raw, k.Key...)
	return encodeFile(comment, raw)
}

// Public returns the matching public key.
func (k SecretKey) Public() PublicKey {
	return PublicKey{KeyNum: k.KeyNum, Key: k.Key.Public().(ed25519.PublicKey)}
}

// Marshal writes the public key in the usign format.
func (p PublicKey) Marshal(comment string) []byte {
	raw := append([]byte(pkAlg), p.KeyNum[:]...)
	return encodeFile(comment, append(raw, p.Key...))
}

// ParsePublicKey reads a usign public key file.
func ParsePublicKey(data []byte) (PublicKey, error) {
	raw, err := decodeFile(data, pubLen)
	if err != nil {
		return PublicKey{}, err
	}
	var p PublicKey
	copy(p.KeyNum[:], raw[2:2+keyNumLen])
	p.Key = ed25519.PublicKey(bytes.Clone(raw[2+keyNumLen:]))
	return p, nil
}

// Sign returns a usign signature file over msg.
func (k SecretKey) Sign(msg []byte) []byte {
	raw := append([]byte(pkAlg), k.KeyNum[:]...)
	raw = append(raw, ed25519.Sign(k.Key, msg)...)
	return encodeFile(fmt.Sprintf("signed by key %x", k.KeyNum), raw)
}

// Verify checks a usign signature file over msg; the key number must match too.
func (p PublicKey) Verify(msg, sigFile []byte) error {
	raw, err := decodeFile(sigFile, sigLen)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw[2:2+keyNumLen], p.KeyNum[:]) {
		return errors.New("signature was made by another key")
	}
	if !ed25519.Verify(p.Key, msg, raw[2+keyNumLen:]) {
		return errors.New("signature does not verify")
	}
	return nil
}
