//go:build !router

package svc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"nmb/internal/ovpn"
)

// ErrHasPKI refuses an import over a PKI the service already has.
var ErrHasPKI = errors.New("ovpn: the service already has a CA")

// Imported says what Import took.
type Imported struct {
	Clients []string `json:"clients"`
	Skipped []string `json:"skipped"` // recorded names without a usable certificate
}

// Import takes the Python box's PKI (owner Q4): the CA, the server pair and the tls-crypt key
// from src/pki, and from src/clients.json the names whose certificate the CA signed, so their
// profiles keep working and can be revoked. Client private keys are never read (Q3). It runs
// as root (`nmb-ovpn import`) and hands the files to the owner of the service's folder.
func Import(src string, st Store) (Imported, error) {
	if st.Exists(ovpn.FileCA) || st.Exists(ovpn.FileCAKey) {
		return Imported{}, ErrHasPKI
	}
	pki := func(n string) ([]byte, error) { return readFile(filepath.Join(src, "pki", n), maxSmall) }
	files := map[string][]byte{}
	for _, n := range []string{ovpn.FileCA, ovpn.FileCAKey, ovpn.FileCert, ovpn.FileKey, ovpn.FileTLSCrypt} {
		b, err := pki(n)
		if err != nil {
			return Imported{}, fmt.Errorf("import %s: %w", n, err)
		}
		files[n] = b
	}
	ca, err := ovpn.LoadAuthority(files[ovpn.FileCA], files[ovpn.FileCAKey])
	if err != nil {
		return Imported{}, fmt.Errorf("import ca: %w", err)
	}
	srv, _, err := ovpn.Pair(files[ovpn.FileCert], files[ovpn.FileKey])
	if err != nil || ca.SignedBy(srv) != nil {
		return Imported{}, fmt.Errorf("import server certificate: %w", ovpn.ErrIssuer)
	}
	if _, err := ovpn.ParseStaticKey(files[ovpn.FileTLSCrypt]); err != nil {
		return Imported{}, fmt.Errorf("import tls-crypt: %w", err)
	}
	reg, res := importClients(src, ca, pki)
	return res, writeImport(st, files, reg)
}

func importClients(src string, ca ovpn.Authority, pki func(string) ([]byte, error)) (Register, Imported) {
	res := Imported{Clients: []string{}, Skipped: []string{}}
	var py struct {
		Clients []struct {
			Name string `json:"name"`
		} `json:"clients"`
	}
	b, err := readFile(filepath.Join(src, "clients.json"), maxRegister)
	if err != nil || json.Unmarshal(b, &py) != nil {
		return Register{}, res
	}
	var reg Register
	seen := map[string]bool{}
	for _, c := range py.Clients {
		if ovpn.CheckName(c.Name) != nil || seen[c.Name] || len(reg.Clients) >= maxEntries {
			res.Skipped = append(res.Skipped, "invalid_name")
			continue
		}
		seen[c.Name] = true
		cb, err := pki(c.Name + ".crt")
		ok := false
		if err == nil {
			if x, perr := ovpn.ParseCert(cb); perr == nil && ca.SignedBy(x) == nil {
				reg.Clients = append(reg.Clients, Client{Name: c.Name, Serial: x.SerialNumber.Text(16),
					Created: x.NotBefore.Unix(), NotAfter: x.NotAfter.Unix(), Migrated: true})
				res.Clients = append(res.Clients, c.Name)
				ok = true
			}
		}
		if !ok {
			res.Skipped = append(res.Skipped, c.Name)
		}
	}
	return reg, res
}

// writeImport writes the files and the register, owned like the folder.
func writeImport(st Store, files map[string][]byte, reg Register) error {
	var fs syscall.Stat_t
	if err := syscall.Stat(st.Dir, &fs); err != nil {
		return fmt.Errorf("import: %w", err)
	}
	if err := st.SaveRegister(reg); err != nil {
		return err
	}
	names := []string{fileRegister}
	for n, b := range files {
		if err := st.Write(n, b); err != nil {
			return err
		}
		names = append(names, n)
	}
	for _, n := range names {
		if err := os.Lchown(st.path(n), int(fs.Uid), int(fs.Gid)); err != nil {
			return fmt.Errorf("import chown: %w", err)
		}
	}
	return nil
}
