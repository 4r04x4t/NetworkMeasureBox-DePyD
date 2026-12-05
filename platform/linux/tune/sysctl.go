package tune

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"nmb/platform"
)

// ProcSys is where the kernel's sysctls are.
const ProcSys = "/proc/sys"

// maxValueBytes bounds a read: every allowed key is one short line.
const maxValueBytes = 256

// maxLinkName is IFNAMSIZ less its NUL.
const maxLinkName = 15

// Sysctl reads and writes allowed sysctls below one root. The files of net/ follow the network
// namespace of the thread that opens them: a caller in another namespace locks its thread there
// (F-04d 4.0.8). Nothing can leave the root (os.Root refuses ".." and links out).
type Sysctl struct{ root *os.Root }

// Open opens the sysctl tree at dir (ProcSys in the product; a fixture folder in tests).
func Open(dir string) (*Sysctl, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fail("sysctl open", dir, err)
	}
	return &Sysctl{root: r}, nil
}

// Close closes the root.
func (s *Sysctl) Close() error { return s.root.Close() }

// Name is one sysctl: an allowed path or template and, for a template, the link.
type Name struct {
	Path string
	Link string
}

// String is the sysctl's file path below the root.
func (n Name) String() string { return strings.ReplaceAll(n.Path, "{link}", n.Link) }

// resolve checks the name against the allow-list and the link grammar.
func resolve(op string, n Name) (Key, string, error) {
	k, ok := lookup(n.Path)
	if !ok {
		return Key{}, "", invalid(op, n.Path, "not in the allow-list")
	}
	if k.PerLink() != (n.Link != "") || (n.Link != "" && !linkName(n.Link)) {
		return Key{}, "", invalid(op, n.Path, "link name")
	}
	return k, n.String(), nil
}

// linkName is the kernel's rule for a link name (dev_valid_name) that is also a safe path
// element: 1-15 bytes, no '/', ':', white space or control byte, not "." or "..".
func linkName(s string) bool {
	if s == "" || len(s) > maxLinkName || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c == '/' || c == ':' || c >= 0x7f {
			return false
		}
	}
	return true
}

func invalid(op, obj, reason string) error {
	return &platform.Error{Op: op, Object: obj, Code: "invalid", Reason: reason}
}

// fail maps a file error to the platform error.
func fail(op, obj string, err error) error {
	var e syscall.Errno
	code := "internal"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = "unsupported" // the kernel lacks the key (a module not loaded, an option not built)
	case errors.Is(err, fs.ErrPermission):
		code = "permission"
	case errors.As(err, &e):
		code = "refused"
	}
	pe := &platform.Error{Op: op, Object: obj, Code: code, Reason: err.Error()}
	if code == "permission" {
		pe.Needs = "CAP_NET_ADMIN"
	}
	return pe
}

// Get reads an allowed sysctl, normalized.
func (s *Sysctl) Get(n Name) (string, error) {
	_, p, err := resolve("sysctl get", n)
	if err != nil {
		return "", err
	}
	return s.read(p)
}

func (s *Sysctl) read(p string) (string, error) {
	f, err := s.root.Open(p)
	if err != nil {
		return "", fail("sysctl get", p, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxValueBytes+1))
	if err != nil {
		return "", fail("sysctl get", p, err)
	}
	if len(b) > maxValueBytes {
		return "", &platform.Error{Op: "sysctl get", Object: p, Code: "lost", Reason: "value over 256 bytes"}
	}
	return normalize(string(b)), nil
}

// Result is one checked write.
type Result struct {
	Name     Name
	Old, New string
	Changed  bool
}

// Set writes an allowed net.* sysctl when it differs and reads it back (F04d-R06). A vm.* key is
// refused here: it is the root action's. The value is checked by the key's type first.
func (s *Sysctl) Set(n Name, value string) (Result, error) {
	k, p, err := resolve("sysctl set", n)
	if err != nil {
		return Result{}, err
	}
	if k.VM {
		return Result{}, &platform.Error{Op: "sysctl set", Object: p, Code: "permission", Needs: "root action tune-system"}
	}
	v, ok := k.check(value)
	if !ok {
		return Result{}, invalid("sysctl set", p, "value out of the key's range")
	}
	old, err := s.read(p)
	if err != nil {
		return Result{}, err
	}
	r := Result{Name: n, Old: old, New: old}
	if old == v {
		return r, nil
	}
	if err := s.write(p, v); err != nil {
		return r, err
	}
	if r.New, err = s.read(p); err != nil {
		return r, err
	}
	r.Changed = r.New != old
	if r.New != v {
		return r, &platform.Error{Op: "sysctl set", Object: p, Code: "refused", Reason: "read back " + r.New}
	}
	return r, nil
}

func (s *Sysctl) write(p, v string) error {
	f, err := s.root.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return fail("sysctl set", p, err)
	}
	_, werr := f.WriteString(v + "\n")
	cerr := f.Close()
	if werr != nil {
		return fail("sysctl set", p, werr)
	}
	if cerr != nil {
		return fail("sysctl set", p, cerr)
	}
	return nil
}
