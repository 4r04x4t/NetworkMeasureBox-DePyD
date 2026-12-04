//go:build !router

package ovpn

import (
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

// The tls-crypt key: 2048 bits in OpenVPN's "static key V1" text form (what `openvpn --genkey
// secret` writes: 16 lines of 32 hex digits between the markers; comment lines start with #).
const (
	StaticKeyBytes = 256
	staticBegin    = "-----BEGIN OpenVPN Static key V1-----"
	staticEnd      = "-----END OpenVPN Static key V1-----"
	staticLine     = 16 // bytes per line
)

// NewStaticKey reads 256 random bytes.
func NewStaticKey(rnd io.Reader) ([]byte, error) {
	k := make([]byte, StaticKeyBytes)
	if _, err := io.ReadFull(rnd, k); err != nil {
		return nil, fmt.Errorf("tls-crypt key: %w", err)
	}
	return k, nil
}

// FormatStaticKey writes the text form.
func FormatStaticKey(k []byte) []byte {
	var b strings.Builder
	b.WriteString("#\n# 2048 bit OpenVPN static key\n#\n" + staticBegin + "\n")
	for i := 0; i < len(k); i += staticLine {
		b.WriteString(hex.EncodeToString(k[i:min(i+staticLine, len(k))]) + "\n")
	}
	b.WriteString(staticEnd + "\n")
	return []byte(b.String())
}

// ParseStaticKey reads the text form strictly: comments, the markers, exactly 512 hex digits.
func ParseStaticKey(b []byte) ([]byte, error) {
	if len(b) > maxPEM {
		return nil, ErrPEM
	}
	var hexText strings.Builder
	state := 0 // 0 before, 1 inside, 2 after
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(ln)
		switch {
		case ln == "" || (state != 1 && strings.HasPrefix(ln, "#")):
		case state == 0 && ln == staticBegin:
			state = 1
		case state == 1 && ln == staticEnd:
			state = 2
		case state == 1:
			hexText.WriteString(ln)
		default:
			return nil, ErrPEM
		}
	}
	k, err := hex.DecodeString(hexText.String())
	if state != 2 || err != nil || len(k) != StaticKeyBytes {
		return nil, ErrPEM
	}
	return k, nil
}
