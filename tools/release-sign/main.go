//go:build !router

// Command release-sign makes and signs a release manifest for the software update (package P-02,
// docs/briefs/P-02.md; owner decision D1, 2026-12-04). It runs on the owner's developer PC only,
// never on a server or in CI. -howto prints the owner's steps; -genkey makes the key when the
// owner runs it; -pub prints the public key for internal/update/keys.go; -manifest writes
// nmb-release.json; -sign writes nmb-release.json.sig and checks it.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nmb/internal/update"
)

const howto = `Release key (owner decision D1): one Ed25519 key, made and kept on the developer PC only.

1. On the developer PC (never on a server, never in CI), as yourself:
     umask 077; mkdir -p ~/.nmb-release
     go run ./tools/release-sign -genkey -key ~/.nmb-release/nmb-release-key
   The key file is written 0600; the tool refuses to overwrite one.
2. Copy it to a USB stick kept offline:
     cp ~/.nmb-release/nmb-release-key /media/<stick>/nmb-release-key
3. Print the public key and put it into slot 1 of internal/update/keys.go (slot 2 stays empty):
     go run ./tools/release-sign -pub -key ~/.nmb-release/nmb-release-key
   Commit that one line. Only the public key is ever committed.
4. Per release, after building nmbd for amd64 and arm64 from the release commit:
     go run ./tools/release-sign -manifest -version 1.2.0 -commit <full commit> \
         -date <commit time, RFC 3339> -file amd64=nmbd-amd64 -file arm64=nmbd-arm64 -out nmb-release.json
     go run ./tools/release-sign -sign -key ~/.nmb-release/nmb-release-key -in nmb-release.json
5. Publish nmb-release.json, nmb-release.json.sig, nmbd-amd64 and nmbd-arm64 as the assets of a
   GitHub release (not a pre-release) of 4r04x4t/NetworkMeasureBox-DePyD.
Until step 3 is in the installed build, every box refuses updates with "no release key".
`

type files []string

func (f *files) String() string     { return strings.Join(*f, ",") }
func (f *files) Set(v string) error { *f = append(*f, v); return nil }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, rand.Reader)) }

func run(args []string, stdout, stderr io.Writer, random io.Reader) int {
	fs := flag.NewFlagSet("release-sign", flag.ContinueOnError)
	fs.SetOutput(stderr)
	how := fs.Bool("howto", false, "print the owner's steps")
	gen := fs.Bool("genkey", false, "make the release key (owner only, on the developer PC)")
	pub := fs.Bool("pub", false, "print the public key of -key")
	man := fs.Bool("manifest", false, "write a manifest")
	sign := fs.Bool("sign", false, "sign -in with -key")
	key := fs.String("key", "", "key file")
	in := fs.String("in", "", "manifest to sign")
	out := fs.String("out", update.ManifestName, "manifest to write")
	version := fs.String("version", "", "release version")
	commit := fs.String("commit", "", "full commit id")
	date := fs.String("date", "", "commit time, RFC 3339")
	var fl files
	fs.Var(&fl, "file", "arch=path, once per architecture")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var err error
	switch {
	case *how:
		_, err = io.WriteString(stdout, howto)
	case *gen:
		err = genKey(*key, random)
	case *pub:
		err = printPub(*key, stdout)
	case *man:
		err = writeManifest(*out, *version, *commit, *date, fl)
	case *sign:
		err = signFile(*key, *in)
	default:
		_, _ = io.WriteString(stderr, "release-sign: give -howto, -genkey, -pub, -manifest or -sign\n")
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "release-sign: %v\n", err)
		return 1
	}
	return 0
}

func genKey(path string, random io.Reader) error {
	if path == "" {
		return errors.New("-key is needed")
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := io.ReadFull(random, seed); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the owner's key path argument, created new
	if err != nil {
		return err
	}
	_, err = f.WriteString(hex.EncodeToString(seed) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func readKey(path string) (ed25519.PrivateKey, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("key file must be readable by the owner only (0600)")
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the owner's own key file
	if err != nil {
		return nil, err
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("key file is not a release key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func printPub(path string, stdout io.Writer) error {
	k, err := readKey(path)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, hex.EncodeToString(k.Public().(ed25519.PublicKey)))
	return err
}

func writeManifest(out, version, commit, date string, fl files) error {
	m := update.Manifest{Format: update.Format, Version: version, Commit: commit, Date: date, Files: map[string]update.File{}}
	for _, f := range fl {
		arch, path, ok := strings.Cut(f, "=")
		if !ok {
			return fmt.Errorf("-file %q: arch=path", f)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- the owner's build output
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m.Files[arch] = update.File{Name: filepath.Base(path), Size: int64(len(b)), SHA256: hex.EncodeToString(sum[:])}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := update.CheckForm(b); err != nil {
		return err
	}
	return os.WriteFile(out, b, 0o644) // #nosec G306 -- a public release file
}

func signFile(keyPath, in string) error {
	k, err := readKey(keyPath)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(in) // #nosec G304 -- the owner's manifest
	if err != nil {
		return err
	}
	sig := ed25519.Sign(k, b)
	if _, err := update.Verify(b, sig, []ed25519.PublicKey{k.Public().(ed25519.PublicKey)}); err != nil {
		return err
	}
	return os.WriteFile(in+".sig", sig, 0o644) // #nosec G306 G703 -- a public release file beside the owner's input
}
