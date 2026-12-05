//go:build !router

package ooni

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
)

// ProgramName is the program's file in the service's home.
const ProgramName = "miniooni"

// ErrHash means the file is not the pinned program.
var ErrHash = errors.New("ooni: the program's SHA-256 is not the pinned one")

// Getter fetches a URL (an http.Client with verified TLS in the service).
type Getter func(ctx context.Context, url string) (*http.Response, error)

// Fetch downloads the pinned asset into dir/miniooni: bounded size, SHA-256 checked before the
// file gets its name, mode 0500. A file that is already the pinned program is kept.
func Fetch(ctx context.Context, get Getter, dir string, a Asset) error {
	dst := filepath.Join(dir, ProgramName)
	if Verify(dst, a) == nil {
		return nil
	}
	resp, err := get(ctx, a.URL())
	if err != nil {
		return fmt.Errorf("ooni: download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ooni: download: status %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".fetch-*")
	if err != nil {
		return fmt.Errorf("ooni: temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	ok, werr := copyHashed(tmp, resp.Body, a.SHA256, ProgramMax)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	switch {
	case werr != nil:
		return fmt.Errorf("ooni: download: %w", werr)
	case !ok:
		return ErrHash
	}
	if err := os.Chmod(tmp.Name(), 0o500); err != nil { // #nosec G302 -- an executable must be r-x; owner-only
		return fmt.Errorf("ooni: mode: %w", err)
	}
	return os.Rename(tmp.Name(), dst)
}

func copyHashed(w io.Writer, r io.Reader, sum string, limit int64) (bool, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, limit+1))
	if err != nil {
		return false, err
	}
	if n > limit {
		return false, errors.New("too large")
	}
	return hex.EncodeToString(h.Sum(nil)) == sum, nil
}

// Verify checks that path is a regular file (no link) with the pinned SHA-256.
func Verify(path string, a Asset) error {
	f, err := OpenVerified(path, a)
	if err != nil {
		return err
	}
	return f.Close()
}

// OpenVerified opens path (no link, close-on-exec), checks that it is a regular file with the
// pinned SHA-256 and returns it rewound: the caller starts this open file
// (/proc/self/fd/N), so what was hashed is what runs.
func OpenVerified(path string, a Asset) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0) // #nosec G304 -- the service's fixed place
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && fi.Mode().IsRegular() {
		var ok bool
		if ok, err = copyHashed(io.Discard, f, a.SHA256, ProgramMax); err == nil && ok {
			if _, err = f.Seek(0, io.SeekStart); err == nil {
				return f, nil
			}
		}
	}
	_ = f.Close()
	return nil, ErrHash
}
