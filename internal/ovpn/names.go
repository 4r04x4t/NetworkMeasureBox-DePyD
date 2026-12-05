//go:build !router

// Package ovpn holds the pure parts of the OpenVPN server (brief N-14): client names, the PKI
// made with crypto/x509 (no openssl program), the tls-crypt key, the server configuration
// writer, the management-socket reader and the client profile. It runs no program and touches
// no file; internal/ovpn/svc is the service around it.
package ovpn

import (
	"errors"
	"strings"
)

// MaxName is the longest client name (Python's grammar, kept so migrated names stay valid).
const MaxName = 64

// reserved are the names of the PKI's own files and OpenVPN's helpers (Python's list); they are
// compared without case.
var reserved = []string{"ca", "server", "tls-crypt", "tls_crypt", "dh", "crl", "index", "serial", "ta"}

// Name errors: a name is refused with its reason, never cleaned (brief 3, "a.b" is not "ab").
var (
	ErrNameEmpty    = errors.New("name_empty")
	ErrNameLong     = errors.New("name_too_long")
	ErrNameChars    = errors.New("name_chars")
	ErrNameReserved = errors.New("name_reserved")
)

// CheckName applies ^[A-Za-z0-9_-]{1,64}$ and the reserved list (REQ-RM-1131, KF-0012).
func CheckName(s string) error {
	switch {
	case s == "":
		return ErrNameEmpty
	case len(s) > MaxName:
		return ErrNameLong
	}
	for i := 0; i < len(s); i++ {
		if !nameByte(s[i]) {
			return ErrNameChars
		}
	}
	for _, r := range reserved {
		if strings.EqualFold(s, r) {
			return ErrNameReserved
		}
	}
	return nil
}

func nameByte(c byte) bool {
	return c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
