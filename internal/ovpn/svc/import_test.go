//go:build !router

package svc

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/ovpn"
)

// pyBox writes a Python box's openvpn folder: SEC 1 keys as `openssl ecparam -genkey` wrote them.
func pyBox(t *testing.T) (string, ovpn.Authority) {
	t.Helper()
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	pki := filepath.Join(dir, "pki")
	_ = os.Mkdir(pki, 0o700)
	ca, _ := ovpn.NewCA(rand.Reader, now)
	srv, _ := ca.IssueServer(rand.Reader, now)
	cl, _ := ca.IssueClient(rand.Reader, now, "phone")
	sec1 := func(i ovpn.Issued) []byte {
		der, _ := x509.MarshalECPrivateKey(i.Key)
		return append([]byte("-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n-----END EC PARAMETERS-----\n"),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})...)
	}
	sk, _ := ovpn.NewStaticKey(rand.Reader)
	files := map[string][]byte{"ca.crt": ovpn.CertPEM(ca.Cert), "ca.key": sec1(ovpn.Issued(ca)),
		"server.crt": ovpn.CertPEM(srv.Cert), "server.key": sec1(srv), "tls-crypt.key": ovpn.FormatStaticKey(sk),
		"phone.crt": ovpn.CertPEM(cl.Cert), "phone.key": []byte("PHONE-PRIVATE-KEY")}
	for n, b := range files {
		_ = os.WriteFile(filepath.Join(pki, n), b, 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, "clients.json"),
		[]byte(`{"clients":[{"name":"phone"},{"name":"gone"},{"name":"../evil"}]}`), 0o600)
	return dir, ca
}

func TestImportPythonPKI(t *testing.T) {
	src, ca := pyBox(t)
	g := newRig(t)
	res, err := Import(src, g.s.Store)
	if err != nil || len(res.Clients) != 1 || res.Clients[0] != "phone" || len(res.Skipped) != 2 {
		t.Fatal(res, err)
	}
	p, err := ensurePKI(g.s.Store, rand.Reader, g.s.Clock.Wall(), func(string) {})
	if err != nil || !p.CA.Cert.Equal(ca.Cert) {
		t.Fatal("CA not kept", err)
	}
	_ = filepath.Walk(g.s.Store.Dir, func(p string, fi os.FileInfo, _ error) error {
		if b, _ := os.ReadFile(p); fi.Mode().IsRegular() && strings.Contains(string(b), "PHONE-PRIVATE-KEY") { // #nosec G122 G304 -- the test's own temp folder; no other writer races the walk
			t.Fatal("client key imported")
		}
		return nil
	})
	if code := g.s.Start(context.Background()); code != "" {
		t.Fatal(code)
	}
	if ents, _ := os.ReadDir(filepath.Join(g.s.Store.Dir, ovpn.DirCCD)); len(ents) != 1 || ents[0].Name() != "phone" {
		t.Fatal("migrated client not on the allow-list")
	}
	if code := g.s.Delete(context.Background(), "phone"); code != "" {
		t.Fatal("migrated client not revocable", code)
	}
	if _, err := Import(src, g.s.Store); err != ErrHasPKI {
		t.Fatal("second import over a CA", err)
	}
}

func TestImportRefusesForeignServer(t *testing.T) {
	src, _ := pyBox(t)
	other, _ := ovpn.NewCA(rand.Reader, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	srv, _ := other.IssueServer(rand.Reader, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	kp, _ := ovpn.KeyPEM(srv.Key)
	_ = os.WriteFile(filepath.Join(src, "pki", "server.crt"), ovpn.CertPEM(srv.Cert), 0o600)
	_ = os.WriteFile(filepath.Join(src, "pki", "server.key"), kp, 0o600)
	g := newRig(t)
	if _, err := Import(src, g.s.Store); err == nil || g.s.Store.Exists(ovpn.FileCA) {
		t.Fatal("foreign server certificate imported", err)
	}
}
