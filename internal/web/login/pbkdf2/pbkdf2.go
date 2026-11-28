package pbkdf2

import "encoding/binary"

// mac holds the inner and outer digests of HMAC-SHA256 with their pads already written (RFC
// 2104): each use starts from copies of them, so a PBKDF2 iteration costs two blocks.
type mac struct {
	inner, outer Digest
}

func newMAC(key []byte) mac {
	var kb [BlockSize]byte
	if len(key) > BlockSize {
		s := Sum256(key)
		copy(kb[:], s[:])
	} else {
		copy(kb[:], key)
	}
	var ipad, opad [BlockSize]byte
	for i := range kb {
		ipad[i] = kb[i] ^ 0x36
		opad[i] = kb[i] ^ 0x5c
	}
	m := mac{inner: *New(), outer: *New()}
	m.inner.Write(ipad[:])
	m.outer.Write(opad[:])
	clear(kb[:])
	clear(ipad[:])
	clear(opad[:])
	return m
}

// sum writes HMAC(key, parts...) into out.
func (m *mac) sum(out *[Size]byte, parts ...[]byte) {
	in := m.inner
	for _, p := range parts {
		in.Write(p)
	}
	var mid [Size]byte
	in.Sum(mid[:0])
	o := m.outer
	o.Write(mid[:])
	o.Sum(out[:0])
}

// HMAC is HMAC-SHA256 of msg under key.
func HMAC(key, msg []byte) [Size]byte {
	m := newMAC(key)
	var out [Size]byte
	m.sum(&out, msg)
	return out
}

// Key derives keyLen bytes from password and salt with iter iterations (RFC 8018 5.2, PRF
// HMAC-SHA256). iter and keyLen below 1 give nil.
func Key(password, salt []byte, iter, keyLen int) []byte {
	if iter < 1 || keyLen < 1 {
		return nil
	}
	m := newMAC(password)
	out := make([]byte, 0, keyLen+Size)
	var idx [4]byte
	var u, t [Size]byte
	for i := uint32(1); len(out) < keyLen; i++ {
		binary.BigEndian.PutUint32(idx[:], i)
		m.sum(&u, salt, idx[:])
		t = u
		for range iter - 1 {
			m.sum(&u, u[:])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t[:]...)
	}
	clear(u[:])
	clear(t[:])
	return out[:keyLen]
}
