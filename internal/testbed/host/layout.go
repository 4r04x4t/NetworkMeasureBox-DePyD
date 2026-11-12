package host

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The roots of the path table (F-04c 3.9.1 and F-04d 4.9.2: RUN, STATE, PERSIST, CACHE, LOG,
// CONFIG and the boot partition).
const (
	RootRun     = "RUN"
	RootState   = "STATE"
	RootPersist = "PERSIST"
	RootCache   = "CACHE"
	RootLog     = "LOG"
	RootConfig  = "CONFIG"
	RootBoot    = "BOOT"
)

// AllRoots lists every root of the table, in a fixed order.
func AllRoots() []string {
	return []string{RootRun, RootState, RootPersist, RootCache, RootLog, RootConfig, RootBoot}
}

// Error codes of the path table, a subset of the platform error codes (F-04d 4.0.5).
const (
	CodeNotFound = "not_found"
	CodeRefused  = "refused"
	CodeInvalid  = "invalid"
)

// PathError is the typed error of the path table: the operation, the root or file id, and a
// code of F-04d 4.0.5.
type PathError struct {
	Op     string
	Object string
	Code   string
	Reason string
}

func (e *PathError) Error() string {
	return fmt.Sprintf("paths %s %s: %s (%s)", e.Op, e.Object, e.Code, e.Reason)
}

// File is a registered file of the file register (F-04c 3.9.3): its root and its name below the
// root, "<component>/<name>".
type File struct {
	Root string
	Name string
}

// PythonEntry is a path of the Python install that the migration bridge needs (F-04d 4.9.6):
// its real absolute path on a Python box. Under Layout it lies at <test folder>/python/<path>.
type PythonEntry struct {
	ID   string
	Path string
}

// Access is what a bridge state allows on a Python entry.
type Access int

// Access levels: Read only, or Read and Write.
const (
	Read Access = iota + 1
	Write
)

// BridgeState names the Python entries one mixed state of the migration uses and how (F-04b
// 3.15, F-04d 4.9.6: Python paths are read only except where a state names a write).
type BridgeState struct {
	ID     string
	Python map[string]Access
}

// Paths is a throwaway path table: every root and every Python entry under one test's folder.
type Paths struct {
	tb     testing.TB
	base   string
	roots  map[string]string
	files  map[string]File
	python map[string]PythonEntry
	state  *BridgeState
}

// LayoutOption changes what Layout registers.
type LayoutOption func(*layoutConfig)

type layoutConfig struct {
	files  map[string]File
	python []PythonEntry
}

// WithFiles registers files of the file register by id (the register itself is
// spec/files/registry.json once it exists).
func WithFiles(files map[string]File) LayoutOption {
	return func(c *layoutConfig) {
		for id, f := range files {
			c.files[id] = f
		}
	}
}

// WithPython replaces the default list of Python entries.
func WithPython(entries []PythonEntry) LayoutOption {
	return func(c *layoutConfig) { c.python = entries }
}

// DefaultPython lists the Python paths F-04d 4.9.6 names for the bridge (the full list will be
// spec/platform/layout.json): the live and the persistent database, nmb.conf and its lock, the
// measurement lock, the install's .source-commit and the update status file.
func DefaultPython() []PythonEntry {
	return []PythonEntry{
		{ID: "python.db.live", Path: "/var/lib/nmb/live/nmb.db"},
		{ID: "python.db.persist", Path: "/var/lib/nmb/persist/nmb.db"},
		{ID: "python.conf", Path: "/etc/nmb/nmb.conf"},
		{ID: "python.conf.lock", Path: "/etc/nmb/nmb.conf.lock"},
		{ID: "python.speedtest.lock", Path: "/run/nmb/speedtest.lock"},
		{ID: "python.source-commit", Path: "/opt/nmb/.source-commit"},
		{ID: "python.update-status", Path: "/var/lib/nmb/update_status.json"},
	}
}

// SystemPaths lists the folders of the system path table of F-04d 4.9.2 (every column: Debian,
// OpenWrt, the migrating box) and of the Python install, as names only: tests check that no
// root of a Layout equals or lies under one of them. Nothing here opens them.
func SystemPaths() []string {
	return []string{
		"/etc/nmb", "/run/nmb", "/run/nmbd", "/var/run/nmb", "/tmp/run/nmb",
		"/var/lib/nmb", "/var/lib/nmbd", "/var/cache/nmb", "/var/cache/nmbd",
		"/var/log/nmb", "/var/log/nmbd", "/tmp/log/nmb", "/tmp/nmb",
		"/boot", "/opt/nmb",
	}
}

// Layout returns a path table whose roots are fresh folders under the test's own folder (RUN
// under a short folder of its own, for the 108-byte socket path limit: see MaxSocketName). There
// is no fallback to a system path: an unknown root or file fails the test, and so does a file or
// Python entry whose name could leave its folder (F-04d 4.9.6, T-PATH-1; KF-0134, KF-0290).
func Layout(t testing.TB, opts ...LayoutOption) *Paths {
	t.Helper()
	cfg := layoutConfig{files: map[string]File{}, python: DefaultPython()}
	for _, o := range opts {
		o(&cfg)
	}
	p := &Paths{tb: t, base: t.TempDir(), roots: map[string]string{}, files: map[string]File{},
		python: map[string]PythonEntry{}}
	if !p.register(cfg) {
		t.FailNow()
		return p
	}
	run, err := makeRun()
	if err != nil {
		t.Fatalf("host.Layout: making the RUN root: %v", err)
		return p
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	p.roots[RootRun] = run
	for _, r := range AllRoots()[1:] {
		p.roots[r] = filepath.Join(p.base, strings.ToLower(r))
	}
	p.mkdirs()
	return p
}

// register takes the files and Python entries of the options; a name that could leave its folder
// or a duplicate id fails the test (they come from data: the file register, layout.json).
func (p *Paths) register(cfg layoutConfig) bool {
	ok := true
	for id, f := range cfg.files {
		if !localName(f.Name) {
			p.tb.Errorf("host.Layout: file %s: name %q is not a plain name below its root", id, f.Name)
			ok = false
		}
		p.files[id] = f
	}
	for _, e := range cfg.python {
		_, dup := p.python[e.ID]
		if e.ID == "" || dup || !pythonPath(e.Path) {
			p.tb.Errorf("host.Layout: Python entry %q (%q): an id must be set once and the path absolute and clean", e.ID, e.Path)
			ok = false
		}
		p.python[e.ID] = e
	}
	return ok
}

// localName reports a slash name below a root: not empty, relative, clean, no ".." element.
func localName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "\\\x00") && path.Clean(name) == name &&
		filepath.IsLocal(filepath.FromSlash(name))
}

// pythonPath reports a real absolute path of the Python install: absolute, clean (so no ".."
// element) and not the root folder itself.
func pythonPath(p string) bool {
	rel, ok := strings.CutPrefix(p, "/")
	return ok && localName(rel)
}

// The socket budget (5.2.1, 5.6.5). sun_path of AF_UNIX holds 108 bytes with the closing NUL,
// so a socket path is at most 107 bytes. RUN is kept short enough that a socket name of up to
// maxSocketName bytes below it fits (RUN/<component>/ctl.sock with a component name of up to
// 38 bytes; F-04's longest so far is db-bridge/ctl.sock, 18 bytes).
const (
	maxSocketPath = 107
	maxSocketName = 48
	maxRunRoot    = maxSocketPath - 1 - maxSocketName
	// maxTempSuffix is the longest random part os.MkdirTemp adds (a uint32 in decimal).
	maxTempSuffix = 10
	runPrefix     = "r"
	// shortTempRoot is the system's temporary folder. It is only the parent of a fresh private
	// RUN folder (mode 0700, removed when the test ends), and only when the inherited TMPDIR is
	// too long for the budget (the gate's is about 89 bytes): never a root itself.
	shortTempRoot  = "/tmp"
	shortRunPrefix = "testbed-run-"
	runRootMode    = 0o700
)

// MaxSocketName is the longest socket name below RUN (for example "priv/ctl.sock") that a
// Layout's RUN root guarantees to fit into a socket address.
func MaxSocketName() int { return maxSocketName }

// makeRun makes the RUN root: under the temporary folder of the test binary when that keeps it
// within the budget, else under shortTempRoot. Each candidate is checked before and after.
func makeRun() (string, error) {
	cands := [][2]string{{os.TempDir(), runPrefix}, {shortTempRoot, shortRunPrefix}}
	var tried []string
	for _, c := range cands {
		if !filepath.IsAbs(c[0]) || len(c[0])+1+len(c[1])+maxTempSuffix > maxRunRoot {
			tried = append(tried, fmt.Sprintf("%s (%d bytes)", c[0], len(c[0])))
			continue
		}
		dir, err := os.MkdirTemp(c[0], c[1])
		if err != nil {
			tried = append(tried, fmt.Sprintf("%s: %v", c[0], err))
			continue
		}
		if info, err := os.Lstat(dir); err != nil || len(dir) > maxRunRoot || info.Mode().Perm() != runRootMode {
			_ = os.RemoveAll(dir)
			tried = append(tried, dir+": not a private folder within the budget")
			continue
		}
		return dir, nil
	}
	return "", fmt.Errorf("no folder keeps RUN within %d bytes (sockets up to %d bytes below it): %s",
		maxRunRoot, maxSocketName, strings.Join(tried, "; "))
}

func (p *Paths) mkdirs() {
	for _, r := range AllRoots() {
		if err := os.MkdirAll(p.roots[r], 0o750); err != nil {
			p.tb.Fatalf("host.Layout: making root %s: %v", r, err)
		}
	}
}

// Base is the test's folder that holds every root except RUN.
func (p *Paths) Base() string { return p.base }

// Dir returns the folder of a root. An unknown root fails the test and returns an error.
func (p *Paths) Dir(root string) (string, error) {
	d, ok := p.roots[root]
	if !ok {
		return "", p.fail(&PathError{Op: "root", Object: root, Code: CodeNotFound, Reason: "no such root"})
	}
	return d, nil
}

// Roots returns a copy of the root table.
func (p *Paths) Roots() map[string]string {
	out := make(map[string]string, len(p.roots))
	for k, v := range p.roots {
		out[k] = v
	}
	return out
}

// Root opens a directory handle of the root (os.Root refuses names that leave it). The caller
// closes it.
func (p *Paths) Root(root string) (*os.Root, error) {
	d, err := p.Dir(root)
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(d)
}

// File returns the root and the name of a registered file.
func (p *Paths) File(id string) (root, name string, err error) {
	f, ok := p.files[id]
	if !ok {
		return "", "", p.fail(&PathError{Op: "file", Object: id, Code: CodeNotFound, Reason: "not registered"})
	}
	if _, ok := p.roots[f.Root]; !ok {
		return "", "", p.fail(&PathError{Op: "file", Object: id, Code: CodeInvalid, Reason: "unknown root " + f.Root})
	}
	if !localName(f.Name) {
		return "", "", p.fail(&PathError{Op: "file", Object: id, Code: CodeInvalid, Reason: "name leaves its root"})
	}
	return f.Root, f.Name, nil
}

// InState returns a copy of the table for one bridge state: only the Python entries the state
// names can be reached, each with its access.
func (p *Paths) InState(s BridgeState) *Paths {
	c := *p
	st := BridgeState{ID: s.ID, Python: map[string]Access{}}
	for id, a := range s.Python {
		st.Python[id] = a
	}
	c.state = &st
	return &c
}

// Python returns where a Python entry lies under the test's folder, for reading or (write true)
// writing. It is refused outside a state that names the entry, and a write where the state names
// only a read.
func (p *Paths) Python(id string, write bool) (string, error) {
	e, ok := p.python[id]
	if !ok {
		return "", p.fail(&PathError{Op: "python", Object: id, Code: CodeNotFound, Reason: "no such Python entry"})
	}
	if p.state == nil {
		return "", p.fail(&PathError{Op: "python", Object: id, Code: CodeRefused, Reason: "no bridge state"})
	}
	a, ok := p.state.Python[id]
	if !ok {
		return "", p.fail(&PathError{Op: "python", Object: id, Code: CodeRefused,
			Reason: "state " + p.state.ID + " does not name it"})
	}
	if write && a != Write {
		return "", p.fail(&PathError{Op: "python", Object: id, Code: CodeRefused,
			Reason: "state " + p.state.ID + " names no write"})
	}
	if !pythonPath(e.Path) {
		return "", p.fail(&PathError{Op: "python", Object: id, Code: CodeInvalid, Reason: "path is not absolute and clean"})
	}
	return filepath.Join(p.base, "python", filepath.FromSlash(strings.TrimPrefix(e.Path, "/"))), nil
}

// PythonIDs lists the Python entries of the table, sorted.
func (p *Paths) PythonIDs() []string {
	ids := make([]string, 0, len(p.python))
	for id := range p.python {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// fail reports a refused lookup to the test and returns the error for the caller.
func (p *Paths) fail(e *PathError) error {
	p.tb.Helper()
	p.tb.Errorf("host.Layout: %v", e)
	return e
}

// IsCode reports whether err is a PathError with the given code.
func IsCode(err error, code string) bool {
	var pe *PathError
	return errors.As(err, &pe) && pe.Code == code
}
