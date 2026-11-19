// Package specfs reads and writes the files of one repository and nothing outside it (brief F-07
// section 7): a path is relative, clean and of a plain grammar, no element of it is a symbolic
// link, and every open goes through os.Root with O_NOFOLLOW, so neither a "..", nor a link, nor
// a link swapped in between the check and the open reaches a file outside the root.
package specfs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"
)

// MaxWalk bounds the entries one walk visits, folders included, so a hostile tree cannot make a
// tool run without end.
const MaxWalk = 100000

// readFlags open a file for reading without following a link, and without waiting: a FIFO or a
// device at the path opens at once and is then refused as not a regular file, where a plain
// open of a FIFO would block the tool until a writer comes.
const readFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// ErrLink is returned for a path with a symbolic link in it.
var ErrLink = errors.New("symbolic link refused")

// ErrTooLarge is returned by ReadFile for a file above its limit.
var ErrTooLarge = errors.New("file above its size limit")

// Repo is one repository root.
type Repo struct {
	root    *os.Root
	walkMax int
}

// Open opens the folder dir as a root.
func Open(dir string) (*Repo, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("specfs: %w", err)
	}
	return &Repo{root: r, walkMax: MaxWalk}, nil
}

// Close releases the root.
func (r *Repo) Close() error { return r.root.Close() }

// CheckPath refuses a path that is empty, absolute, not clean, holds "." or ".." elements or a
// byte outside [A-Za-z0-9._+-] in an element.
func CheckPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || path.Clean(rel) != rel {
		return fmt.Errorf("path %q is not a clean relative path", rel)
	}
	for _, e := range strings.Split(rel, "/") {
		if e == "." || e == ".." || strings.Trim(e, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._+-") != "" {
			return fmt.Errorf("path %q has the element %q outside the path grammar", rel, e)
		}
	}
	return nil
}

// noLinks checks every element of rel with Lstat: none may be a symbolic link. A missing element
// ends the check (the open that follows reports it).
func (r *Repo) noLinks(rel string) error {
	if err := CheckPath(rel); err != nil {
		return err
	}
	elems := strings.Split(rel, "/")
	for i := range elems {
		p := strings.Join(elems[:i+1], "/")
		fi, err := r.root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: %w", p, ErrLink)
		}
	}
	return nil
}

// ReadFile reads a regular file of at most max bytes.
func (r *Repo) ReadFile(rel string, max int) ([]byte, error) {
	if err := r.noLinks(rel); err != nil {
		return nil, err
	}
	f, err := r.root.OpenFile(rel, readFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", rel)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		return nil, fmt.Errorf("%s: %w (%d bytes)", rel, ErrTooLarge, max)
	}
	return data, nil
}

// ReadHead reads at most the first n bytes of a regular file.
func (r *Repo) ReadHead(rel string, n int) ([]byte, error) {
	if err := r.noLinks(rel); err != nil {
		return nil, err
	}
	f, err := r.root.OpenFile(rel, readFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", rel)
	}
	return io.ReadAll(io.LimitReader(f, int64(n)))
}

// Exists reports whether rel exists (as anything); a link in its path is an error.
func (r *Repo) Exists(rel string) (bool, error) {
	if err := r.noLinks(rel); err != nil {
		return false, err
	}
	_, err := r.root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// IsDir reports whether rel is a folder (not a link to one).
func (r *Repo) IsDir(rel string) bool {
	if r.noLinks(rel) != nil {
		return false
	}
	fi, err := r.root.Lstat(rel)
	return err == nil && fi.IsDir()
}

// WriteFile writes data to rel through a new file in the same folder and a rename, so a reader
// never sees half a file and a link at rel is replaced, never followed. Missing parent folders
// are made.
func (r *Repo) WriteFile(rel string, data []byte) error {
	if err := r.noLinks(rel); err != nil {
		return err
	}
	if dir := path.Dir(rel); dir != "." {
		if err := r.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := r.noLinks(dir); err != nil {
			return err
		}
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	// A new name each time: a temporary file left by a run that was killed never blocks a later
	// write, and every failure below removes the one this write made.
	tmp := rel + ".specfs-" + hex.EncodeToString(suffix[:])
	f, err := r.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = r.root.Rename(tmp, rel)
	}
	if werr != nil {
		_ = r.root.Remove(tmp)
	}
	return werr
}

// Entry is one path a walk found.
type Entry struct {
	Path string
	Link bool // a symbolic link (never followed)
	Odd  bool // neither a regular file, a folder nor a link, or a name outside the path grammar
}

// Walk lists every file below the folder rel, sorted, without following links: links and odd
// entries are listed with their flag, so the caller can refuse them. A missing folder gives an
// empty list.
func (r *Repo) Walk(rel string) ([]Entry, error) {
	if !r.IsDir(rel) {
		if ok, err := r.Exists(rel); ok || err != nil {
			return nil, fmt.Errorf("%s: not a folder", rel)
		}
		return nil, nil
	}
	var out []Entry
	visited := 0
	err := fs.WalkDir(r.root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if visited++; visited > r.walkMax {
			return fmt.Errorf("%s: more than %d entries", rel, r.walkMax)
		}
		if d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		out = append(out, Entry{Path: p, Link: d.Type()&fs.ModeSymlink != 0, Odd: !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 || CheckPath(p) != nil})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}
