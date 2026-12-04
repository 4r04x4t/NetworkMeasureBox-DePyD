//go:build !router

package svc

import (
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nmb/internal/ovpn"
)

// crlRenew: the CRL is signed again when less than this is left of it.
const crlRenew = 30 * 24 * time.Hour

// PKI is the loaded authority and the tls-crypt key text.
type PKI struct {
	CA       ovpn.Authority
	TLSCrypt []byte
}

// ensurePKI loads the CA, server pair and tls-crypt key, making what is missing; a server
// certificate without serverAuth is reissued from the same CA (KF-0202, REQ-TS-0116).
func ensurePKI(st Store, rnd io.Reader, now time.Time, logf func(string)) (PKI, error) {
	ca, err := loadOrNewCA(st, rnd, now)
	if err != nil {
		return PKI{}, err
	}
	if err := ensureServer(st, ca, rnd, now, logf); err != nil {
		return PKI{}, err
	}
	tc, err := st.Read(ovpn.FileTLSCrypt)
	if err == nil {
		_, err = ovpn.ParseStaticKey(tc)
	}
	if err != nil {
		k, kerr := ovpn.NewStaticKey(rnd)
		if kerr != nil {
			return PKI{}, kerr
		}
		tc = ovpn.FormatStaticKey(k)
		if err := st.Write(ovpn.FileTLSCrypt, tc); err != nil {
			return PKI{}, err
		}
	}
	return PKI{CA: ca, TLSCrypt: tc}, nil
}

func loadOrNewCA(st Store, rnd io.Reader, now time.Time) (ovpn.Authority, error) {
	c, cerr := st.Read(ovpn.FileCA)
	k, kerr := st.Read(ovpn.FileCAKey)
	if cerr == nil && kerr == nil {
		return ovpn.LoadAuthority(c, k)
	}
	if st.Exists(ovpn.FileCA) || st.Exists(ovpn.FileCAKey) {
		return ovpn.Authority{}, errors.New("ca: one half missing") // never replace a CA silently
	}
	ca, err := ovpn.NewCA(rnd, now)
	if err != nil {
		return ovpn.Authority{}, err
	}
	kp, err := ovpn.KeyPEM(ca.Key)
	if err != nil {
		return ovpn.Authority{}, err
	}
	if err := st.Write(ovpn.FileCAKey, kp); err != nil {
		return ovpn.Authority{}, err
	}
	return ca, st.Write(ovpn.FileCA, ovpn.CertPEM(ca.Cert))
}

func ensureServer(st Store, ca ovpn.Authority, rnd io.Reader, now time.Time, logf func(string)) error {
	c, cerr := st.Read(ovpn.FileCert)
	k, kerr := st.Read(ovpn.FileKey)
	if cerr == nil && kerr == nil {
		cert, _, err := ovpn.Pair(c, k)
		if err == nil && ca.SignedBy(cert) == nil && ovpn.HasServerAuth(cert) && now.Before(cert.NotAfter.Add(-crlRenew)) {
			return nil
		}
		logf("ovpn_server_cert_reissued")
	}
	srv, err := ca.IssueServer(rnd, now)
	if err != nil {
		return err
	}
	kp, err := ovpn.KeyPEM(srv.Key)
	if err != nil {
		return err
	}
	if err := st.Write(ovpn.FileKey, kp); err != nil {
		return err
	}
	return st.Write(ovpn.FileCert, ovpn.CertPEM(srv.Cert))
}

// writeCRL signs the register's revocations into crl.pem with the next number.
func writeCRL(st Store, ca ovpn.Authority, rnd io.Reader, now time.Time, reg *Register) error {
	list := make([]ovpn.Revoked, 0, len(reg.Revoked))
	for _, r := range reg.Revoked {
		n, ok := new(big.Int).SetString(r.Serial, 16)
		if !ok {
			return ErrRegister
		}
		list = append(list, ovpn.Revoked{Serial: n, At: time.Unix(r.At, 0).UTC()})
	}
	reg.CRLNumber++
	b, err := ca.CRL(rnd, now, reg.CRLNumber, list)
	if err != nil {
		return err
	}
	return st.Write(ovpn.FileCRL, b)
}

// crlDue reports a missing CRL or one that runs out within crlRenew.
func crlDue(st Store, now time.Time) bool {
	fi, err := os.Lstat(filepath.Join(st.Dir, ovpn.FileCRL))
	return err != nil || now.After(fi.ModTime().Add(ovpn.CRLLifetime-crlRenew))
}

// syncCCD makes the allow-list folder hold exactly one empty file per recorded client
// (ccd-exclusive: a name without a file is refused even with a valid certificate).
func syncCCD(st Store, clients []Client) error {
	dir := filepath.Join(st.Dir, ovpn.DirCCD)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("ccd: %w", err)
	}
	want := map[string]bool{}
	for _, c := range clients {
		want[c.Name] = true
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("ccd: %w", err)
	}
	for _, e := range ents {
		if !want[e.Name()] || !e.Type().IsRegular() {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("ccd: %w", err)
			}
		}
	}
	for n := range want {
		f, err := os.OpenFile(filepath.Join(dir, n), os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- a checked client name in the own folder
		if err != nil {
			return fmt.Errorf("ccd: %w", err)
		}
		_ = f.Close()
	}
	return nil
}
