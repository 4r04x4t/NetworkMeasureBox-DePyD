//go:build !router

package addons

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
)

// The add-on files shipped with NMB (package ADDONS-FIX; roadmap 6B.1, 6B.2): the install kit
// copies addons/{theme,cli} of the repository to <lib>/addons/{theme,cli}. <lib> is
// /usr/lib/nmbd, or /usr/local/lib/nmbd on an image-based (ostree) system, as for the kit.
// A shipped file is offered, never used as it is: a theme goes through the checker and the
// install of the store like an upload; a CLI scheme is read by internal/addons/termcolor.
const (
	ShippedUsr   = "/usr/lib/nmbd/addons"
	ShippedLocal = "/usr/local/lib/nmbd/addons"
	ostreeMark   = "/run/ostree-booted"
	// ThemeFolder and CLIFolder are the kinds' folders below the shipped root.
	ThemeFolder = "theme"
	CLIFolder   = "cli"
	// MaxShipped bounds the files read from one folder; more are left out.
	MaxShipped = 32
	sigSuffix  = ".sig"
)

// shippedName is the closed grammar of a shipped file's name: an add-on id and the suffix.
var shippedName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}\.(json|nmbtheme)$`)

// ValidShippedName reports whether name is a possible shipped theme file's name (no path, no dot file).
func ValidShippedName(name string) bool { return shippedName.MatchString(name) }

// ShippedRoot is the shipped folder of this machine; exists reports a path.
func ShippedRoot(exists func(string) bool) string {
	if exists(ostreeMark) {
		return ShippedLocal
	}
	return ShippedUsr
}

// Shipped is one shipped file: its name, its bytes and its detached signature (nil: none).
type Shipped struct {
	Name  string
	Bytes []byte
	Sig   []byte
}

// ReadShipped reads the files of one shipped folder in name order: only names of the grammar,
// only regular files (no link is followed), at most most bytes each and a signature of exactly
// sigSize bytes. A file that breaks a rule is left out; a missing folder is no file.
func ReadShipped(dir string, most, sigSize int) ([]Shipped, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("shipped add-ons: %w", err)
	}
	sort.Slice(ents, func(a, b int) bool { return ents[a].Name() < ents[b].Name() })
	var out []Shipped
	for _, e := range ents {
		if len(out) >= MaxShipped || !ValidShippedName(e.Name()) {
			continue
		}
		b, err := ReadRegular(filepath.Join(dir, e.Name()), most)
		if err != nil {
			continue
		}
		f := Shipped{Name: e.Name(), Bytes: b}
		if sig, err := ReadRegular(filepath.Join(dir, e.Name()+sigSuffix), sigSize); err == nil && len(sig) == sigSize {
			f.Sig = sig
		}
		out = append(out, f)
	}
	return out, nil
}

// ErrNotRegular is a path that is a link, a folder, a device or a FIFO.
var ErrNotRegular = errors.New("not a regular file")

// ErrTooLarge is a file over the bound.
var ErrTooLarge = errors.New("file too large")

// ReadRegular reads a regular file of at most most bytes: opened without following a link and
// without blocking (a FIFO), checked by fstat on the handle, read to most+1 bytes at most.
func ReadRegular(path string, most int) ([]byte, error) { return readRegular(path, most, false) }

// ReadRootRegular is ReadRegular for a file that must also be owned by root and not writable by
// a group or other users (checked on the open handle).
func ReadRootRegular(path string, most int) ([]byte, error) { return readRegular(path, most, true) }

func readRegular(path string, most int, rootOnly bool) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0) // #nosec G304 -- a regular file only, no link followed, size bounded
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); rootOnly && (!ok || sys.Uid != 0 || st.Mode().Perm()&0o022 != 0) {
		return nil, ErrNotRegular
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(most)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > most {
		return nil, ErrTooLarge
	}
	return b, nil
}
