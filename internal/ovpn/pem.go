//go:build !router

package ovpn

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
)

func randInt(rnd io.Reader, max *big.Int) (*big.Int, error) { return rand.Int(rnd, max) }

// CertPEM is the certificate's PEM text.
func CertPEM(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

// KeyPEM is the key as PKCS#8 PEM.
func KeyPEM(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, fmt.Errorf("key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// one returns the single PEM block of type typ in b; any other text or a second block is refused.
func one(b []byte, types ...string) (*pem.Block, error) {
	if len(b) > maxPEM {
		return nil, ErrPEM
	}
	var found *pem.Block
	rest := b
	for {
		blk, r := pem.Decode(rest)
		if blk == nil {
			break
		}
		rest = r
		if blk.Type == "EC PARAMETERS" { // openssl ecparam -genkey writes it before the key
			continue
		}
		if found != nil || !oneOf(blk.Type, types) || len(blk.Headers) != 0 {
			return nil, ErrPEM
		}
		found = blk
	}
	if found == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, ErrPEM
	}
	return found, nil
}

func oneOf(s string, list []string) bool {
	for _, v := range list {
		if s == v {
			return true
		}
	}
	return false
}

// ParseCert reads one PEM certificate.
func ParseCert(b []byte) (*x509.Certificate, error) {
	blk, err := one(b, "CERTIFICATE")
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(blk.Bytes)
}

// ParseKey reads one EC P-256 private key, SEC 1 (Python's openssl) or PKCS#8.
func ParseKey(b []byte) (*ecdsa.PrivateKey, error) {
	blk, err := one(b, "EC PRIVATE KEY", "PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	var k *ecdsa.PrivateKey
	if blk.Type == "EC PRIVATE KEY" {
		k, err = x509.ParseECPrivateKey(blk.Bytes)
	} else {
		var any any
		any, err = x509.ParsePKCS8PrivateKey(blk.Bytes)
		k, _ = any.(*ecdsa.PrivateKey)
	}
	if err != nil || k == nil || k.Curve != elliptic.P256() {
		return nil, ErrPEM
	}
	return k, nil
}

// Pair reads a certificate with its key and checks that they belong together.
func Pair(certPEM, keyPEM []byte) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	c, err := ParseCert(certPEM)
	if err != nil {
		return nil, nil, err
	}
	k, err := ParseKey(keyPEM)
	if err != nil {
		return nil, nil, err
	}
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&k.PublicKey) {
		return nil, nil, ErrKeyMatch
	}
	return c, k, nil
}

// LoadAuthority reads the CA pair; the certificate must be a CA that may sign certificates and CRLs.
func LoadAuthority(certPEM, keyPEM []byte) (Authority, error) {
	c, k, err := Pair(certPEM, keyPEM)
	if err != nil {
		return Authority{}, err
	}
	// Python's openssl req -x509 wrote no key usage at all; when there is one it must allow signing.
	if !c.IsCA || (c.KeyUsage != 0 && c.KeyUsage&x509.KeyUsageCertSign == 0) {
		return Authority{}, ErrNotCA
	}
	return Authority{Cert: c, Key: k}, nil
}
