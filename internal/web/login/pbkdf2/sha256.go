// Package pbkdf2 is SHA-256 (FIPS 180-4), HMAC-SHA256 (RFC 2104) and PBKDF2-HMAC-SHA256
// (RFC 8018 section 5.2) written here, for the router Web UI's login (package S-01r, brief
// docs/briefs/S-01r.md D1). The standard library's crypto packages are not used on purpose:
// since the toolchain's FIPS 140 module, crypto/sha256 links crypto/internal/fips140/drbg, whose
// 32 MiB zero-filled array made the router's nmbd a program the 32 MiB board refused to start
// (RT-1043b2a). This package imports encoding/binary and nothing else; its tests hold it against
// the published vectors and against crypto/sha256 (in the test binary only).
package pbkdf2

import "encoding/binary"

// Size is the length of a SHA-256 digest in bytes; BlockSize the length of its block.
const (
	Size      = 32
	BlockSize = 64
)

// iv are the initial hash values (FIPS 180-4 5.3.3).
var iv = [8]uint32{0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19}

// k are the round constants (FIPS 180-4 4.2.2).
var k = [64]uint32{
	0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
	0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
	0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
	0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
	0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
	0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
	0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
	0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
}

func rotr(x uint32, n uint) uint32 { return x>>n | x<<(32-n) }

// block runs the compression function over one 64-byte block (FIPS 180-4 6.2.2), big-endian.
func block(h *[8]uint32, p []byte) {
	var w [64]uint32
	for i := range 16 {
		w[i] = binary.BigEndian.Uint32(p[4*i:])
	}
	for i := 16; i < 64; i++ {
		s0 := rotr(w[i-15], 7) ^ rotr(w[i-15], 18) ^ w[i-15]>>3
		s1 := rotr(w[i-2], 17) ^ rotr(w[i-2], 19) ^ w[i-2]>>10
		w[i] = w[i-16] + s0 + w[i-7] + s1
	}
	a, b, c, d, e, f, g, hh := h[0], h[1], h[2], h[3], h[4], h[5], h[6], h[7]
	for i := range 64 {
		t1 := hh + (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) + (e&f ^ ^e&g) + k[i] + w[i]
		t2 := (rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) + (a&b ^ a&c ^ b&c)
		hh, g, f, e, d, c, b, a = g, f, e, d+t1, c, b, a, t1+t2
	}
	h[0] += a
	h[1] += b
	h[2] += c
	h[3] += d
	h[4] += e
	h[5] += f
	h[6] += g
	h[7] += hh
}

// Digest is a running SHA-256; use New (the zero value has no initial hash values).
type Digest struct {
	h   [8]uint32
	buf [BlockSize]byte
	n   int    // bytes in buf
	len uint64 // bytes written in all
}

// New returns a fresh SHA-256.
func New() *Digest {
	d := &Digest{}
	d.Reset()
	return d
}

// Reset starts the digest again.
func (d *Digest) Reset() { *d = Digest{h: iv} }

// Write adds p; it never fails.
func (d *Digest) Write(p []byte) {
	d.len += uint64(len(p))
	if d.n > 0 {
		c := copy(d.buf[d.n:], p)
		d.n += c
		p = p[c:]
		if d.n < BlockSize {
			return
		}
		block(&d.h, d.buf[:])
		d.n = 0
	}
	for len(p) >= BlockSize {
		block(&d.h, p[:BlockSize])
		p = p[BlockSize:]
	}
	d.n = copy(d.buf[:], p)
}

// Sum appends the digest of what was written to b; the running digest is not changed.
func (d *Digest) Sum(b []byte) []byte {
	c := *d
	var pad [BlockSize + 8]byte
	pad[0] = 0x80
	// pad to 56 mod 64, then the length in bits, big-endian
	n := (BlockSize - 8 - (c.n + 1) + 2*BlockSize) % BlockSize
	binary.BigEndian.PutUint64(pad[1+n:], c.len*8)
	c.Write(pad[:1+n+8])
	var out [Size]byte
	for i, v := range c.h {
		binary.BigEndian.PutUint32(out[4*i:], v)
	}
	return append(b, out[:]...)
}

// Sum256 is the SHA-256 of p.
func Sum256(p []byte) [Size]byte {
	d := New()
	d.Write(p)
	var out [Size]byte
	d.Sum(out[:0])
	return out
}

// Equal compares two byte strings in a time that depends on their lengths only (roadmap QB 7):
// every byte is looked at, wherever the first difference is.
func Equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
