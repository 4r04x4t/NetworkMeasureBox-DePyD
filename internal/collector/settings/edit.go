//go:build !router

package settings

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
)

const (
	tokenPrefix    = "nmbc_" // as the Python server's tokens (function Settings.add_token)
	tokenRandBytes = 24      // 32 URL-safe base64 characters
)

// ValidName is the rule for a new token name: 1 to 64 of A-Z a-z 0-9 . _ -. Names already in a
// file (a Python server took any text) are kept as data and can be revoked.
func ValidName(n string) bool {
	if n == "" || len(n) > MaxNameLen {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// NewTokenValue makes a fresh device key from the system's random source.
func NewTokenValue() (string, error) {
	b := make([]byte, tokenRandBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Snapshot) clone() *Snapshot {
	c := &Snapshot{AdminPassword: s.AdminPassword, TLSCert: s.TLSCert, TLSKey: s.TLSKey,
		Tokens: append([]Token(nil), s.Tokens...), top: map[string]json.RawMessage{},
		toks: map[string]map[string]json.RawMessage{}}
	for k, v := range s.top {
		c.top[k] = v
	}
	for k, v := range s.toks {
		c.toks[k] = v
	}
	return c
}

// WithToken is the snapshot with a new token. A name that exists, also a revoked one, is
// refused: a name is unique for the life of the data folder (brief S-13 5.3).
func (s *Snapshot) WithToken(name, digest string, created, maxBoxes int64) (*Snapshot, error) {
	if !ValidName(name) {
		return nil, ErrName
	}
	if maxBoxes < 1 || maxBoxes > MaxBoxesMax {
		return nil, ErrMaxBoxes
	}
	if _, ok := s.Token(name); ok {
		return nil, ErrExists
	}
	c := s.clone()
	c.Tokens = append(c.Tokens, Token{Name: name, Digest: digest, Created: created, MaxBoxes: maxBoxes})
	sortTokens(c.Tokens)
	return c, nil
}

// WithRevoked is the snapshot with the token turned into a tombstone (its digest dropped).
func (s *Snapshot) WithRevoked(name string) (*Snapshot, error) {
	c := s.clone()
	for i := range c.Tokens {
		if c.Tokens[i].Name == name && !c.Tokens[i].Revoked {
			c.Tokens[i].Revoked, c.Tokens[i].Digest = true, ""
			return c, nil
		}
	}
	return nil, ErrUnknown
}

// WithTLS is the snapshot with the certificate and key paths ("" and "": the self-signed one).
func (s *Snapshot) WithTLS(cert, key string) *Snapshot {
	c := s.clone()
	c.TLSCert, c.TLSKey = cert, key
	return c
}

// WithPassword is the snapshot with a new admin password hash.
func (s *Snapshot) WithPassword(hash string) *Snapshot {
	c := s.clone()
	c.AdminPassword = hash
	return c
}

func sortTokens(t []Token) {
	for i := 1; i < len(t); i++ {
		for j := i; j > 0 && t[j].Name < t[j-1].Name; j-- {
			t[j], t[j-1] = t[j-1], t[j]
		}
	}
}
