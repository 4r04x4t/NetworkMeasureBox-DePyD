//go:build !router

// Package update is the general build's software update (package P-02, docs/briefs/P-02.md): the
// signed release manifest and its checks, the owner-started fetch into nmbd's state folder, and
// the root helper's apply with automatic rollback. The router build links none of it.
package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Bounds (brief 2): the manifest, its signature and one release binary.
const (
	MaxManifest = 16 << 10
	MaxBinary   = 64 << 20
	SigSize     = 64 // ed25519.SignatureSize
	Format      = 1
)

// File names of a release and of the staging folder.
const (
	ManifestName = "nmb-release.json"
	SigName      = "nmb-release.json.sig"
	BinaryName   = "nmbd.new"
	ReadyName    = "ready"
	StatusName   = "update_status.json"
)

// Errors a caller shows as they are (stable texts).
var (
	ErrNoKey       = errors.New("no release key")
	ErrSignature   = errors.New("signature does not verify")
	ErrManifest    = errors.New("manifest not valid")
	ErrNoArch      = errors.New("release has no file for this architecture")
	ErrNotNewer    = errors.New("no newer release")
	ErrUnknown     = errors.New("installed version unknown")
	ErrFileSize    = errors.New("file size does not match the manifest")
	ErrFileSHA     = errors.New("file SHA-256 does not match the manifest")
	ErrFileTooLong = errors.New("file larger than allowed")
)

// File is one architecture's binary in the manifest.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest is a release: what the owner signed.
type Manifest struct {
	Format  int             `json:"format"`
	Version string          `json:"version"`
	Commit  string          `json:"commit"`
	Date    string          `json:"date"`
	Files   map[string]File `json:"files"`
}

// Installed is the running build: its commit and commit time (buildinfo vcs.revision, vcs.time).
type Installed struct {
	Commit string
	Time   time.Time
}

var (
	wordRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`) // no leading '-' (REQ-CL-0402)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
	shaRE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	arches   = map[string]bool{"amd64": true, "arm64": true}
)

// Verify checks the signature with the keys (any one), then the manifest's form. No key: ErrNoKey.
func Verify(manifest, sig []byte, keys []ed25519.PublicKey) (Manifest, error) {
	if len(keys) == 0 {
		return Manifest{}, ErrNoKey
	}
	if len(manifest) == 0 || len(manifest) > MaxManifest || len(sig) != SigSize {
		return Manifest{}, ErrSignature
	}
	ok := false
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, manifest, sig) {
			ok = true
			break
		}
	}
	if !ok {
		return Manifest{}, ErrSignature
	}
	return parse(manifest)
}

func parse(b []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || dec.More() {
		return Manifest{}, ErrManifest
	}
	if m.Format != Format || !wordRE.MatchString(m.Version) || !commitRE.MatchString(m.Commit) || len(m.Files) == 0 || len(m.Files) > len(arches) {
		return Manifest{}, ErrManifest
	}
	if _, err := time.Parse(time.RFC3339, m.Date); err != nil {
		return Manifest{}, ErrManifest
	}
	for a, f := range m.Files {
		if !arches[a] || !wordRE.MatchString(f.Name) || f.Size < 1 || f.Size > MaxBinary || !shaRE.MatchString(f.SHA256) {
			return Manifest{}, ErrManifest
		}
	}
	return m, nil
}

// When is the manifest's date (parse checked it).
func (m Manifest) When() time.Time {
	t, _ := time.Parse(time.RFC3339, m.Date)
	return t
}

// Offer is the file to install for arch when the release is newer than the installed build: a
// different commit with a later date (REQ-RE-0164, REQ-TS-0083: never equal or older code).
func Offer(m Manifest, in Installed, arch string) (File, error) {
	if !commitRE.MatchString(in.Commit) || in.Time.IsZero() {
		return File{}, ErrUnknown
	}
	if m.Commit == in.Commit || !m.When().After(in.Time) {
		return File{}, ErrNotNewer
	}
	f, ok := m.Files[arch]
	if !ok {
		return File{}, ErrNoArch
	}
	return f, nil
}

// Copy copies r to w while counting and hashing, and checks size and SHA-256 against f. It
// reads at most f.Size+1 bytes.
func Copy(w io.Writer, r io.Reader, f File) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, f.Size+1))
	if err != nil {
		return fmt.Errorf("reading the file: %w", err)
	}
	if n != f.Size {
		return ErrFileSize
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return ErrFileSHA
	}
	return nil
}

// CheckForm checks a manifest's form without a signature (tools/release-sign, before signing).
func CheckForm(b []byte) error {
	if len(b) > MaxManifest {
		return ErrManifest
	}
	_, err := parse(b)
	return err
}
