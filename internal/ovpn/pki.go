//go:build !router

package ovpn

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"time"
)

// Lifetimes and names (owner 2026-12-04: CA 10 years, every other certificate 825 days).
const (
	CALifetime   = 10 * 365 * 24 * time.Hour
	LeafLifetime = 825 * 24 * time.Hour
	CRLLifetime  = 825 * 24 * time.Hour
	CAName       = "NMB-OpenVPN-CA" // Python's subject, so migrated and new certificates read alike
	ServerName   = "nmb-vpn-server" // the clients' verify-x509-name
	serialBits   = 127
	backdate     = 5 * time.Minute // clock skew between box and client
	maxPEM       = 16 << 10
)

// PKI errors.
var (
	ErrPEM      = errors.New("ovpn: not one PEM block of the expected type")
	ErrKeyMatch = errors.New("ovpn: key does not belong to the certificate")
	ErrNotCA    = errors.New("ovpn: certificate is not a CA")
	ErrIssuer   = errors.New("ovpn: certificate not signed by the CA")
)

// Authority is the CA: its certificate and key.
type Authority struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// Issued is a certificate with its key (the key is the caller's to keep or hand out once).
type Issued struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// NewCA makes an EC P-256 CA valid CALifetime from now.
func NewCA(rnd io.Reader, now time.Time) (Authority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rnd)
	if err != nil {
		return Authority{}, fmt.Errorf("ca key: %w", err)
	}
	serial, err := newSerial(rnd)
	if err != nil {
		return Authority{}, err
	}
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: CAName},
		NotBefore: now.Add(-backdate), NotAfter: now.Add(CALifetime), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rnd, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return Authority{}, fmt.Errorf("ca cert: %w", err)
	}
	c, err := x509.ParseCertificate(der)
	return Authority{Cert: c, Key: key}, err
}

// IssueServer makes the server certificate: serverAuth and digitalSignature (KF-0202).
func (a Authority) IssueServer(rnd io.Reader, now time.Time) (Issued, error) {
	return a.issue(rnd, now, ServerName, x509.ExtKeyUsageServerAuth)
}

// IssueClient makes a client certificate for a checked name: clientAuth.
func (a Authority) IssueClient(rnd io.Reader, now time.Time, name string) (Issued, error) {
	if err := CheckName(name); err != nil {
		return Issued{}, err
	}
	return a.issue(rnd, now, name, x509.ExtKeyUsageClientAuth)
}

func (a Authority) issue(rnd io.Reader, now time.Time, cn string, eku x509.ExtKeyUsage) (Issued, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rnd)
	if err != nil {
		return Issued{}, fmt.Errorf("leaf key: %w", err)
	}
	serial, err := newSerial(rnd)
	if err != nil {
		return Issued{}, err
	}
	end := now.Add(LeafLifetime)
	if end.After(a.Cert.NotAfter) {
		end = a.Cert.NotAfter // never outlives its CA
	}
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: cn},
		NotBefore: now.Add(-backdate), NotAfter: end, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyAgreement, ExtKeyUsage: []x509.ExtKeyUsage{eku}}
	der, err := x509.CreateCertificate(rnd, tpl, a.Cert, &key.PublicKey, a.Key)
	if err != nil {
		return Issued{}, fmt.Errorf("leaf cert: %w", err)
	}
	c, err := x509.ParseCertificate(der)
	return Issued{Cert: c, Key: key}, err
}

// Revoked is one entry of the CRL.
type Revoked struct {
	Serial *big.Int
	At     time.Time
}

// CRL signs the revocation list (crl-verify; OpenVPN rereads it when the file changes).
func (a Authority) CRL(rnd io.Reader, now time.Time, number int64, list []Revoked) ([]byte, error) {
	entries := make([]x509.RevocationListEntry, 0, len(list))
	for _, r := range list {
		entries = append(entries, x509.RevocationListEntry{SerialNumber: r.Serial, RevocationTime: r.At})
	}
	tpl := &x509.RevocationList{Number: big.NewInt(number), ThisUpdate: now.Add(-backdate),
		NextUpdate: now.Add(CRLLifetime), RevokedCertificateEntries: entries}
	der, err := x509.CreateRevocationList(rnd, tpl, a.Cert, a.Key)
	if err != nil {
		return nil, fmt.Errorf("crl: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der}), nil
}

// HasServerAuth reports whether clients with remote-cert-tls server accept the certificate.
func HasServerAuth(c *x509.Certificate) bool {
	return slices.Contains(c.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && c.KeyUsage&x509.KeyUsageDigitalSignature != 0
}

// SignedBy checks that c was issued by a's certificate.
func (a Authority) SignedBy(c *x509.Certificate) error {
	if err := c.CheckSignatureFrom(a.Cert); err != nil {
		return fmt.Errorf("%w: %v", ErrIssuer, err)
	}
	return nil
}

func newSerial(rnd io.Reader) (*big.Int, error) {
	n, err := randInt(rnd, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, fmt.Errorf("serial: %w", err)
	}
	return n.Add(n, big.NewInt(1)), nil // positive, never zero
}
