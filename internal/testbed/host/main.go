// Package host isolates a test from the machine it runs on (brief F-06 5.2): private folders and
// environment per test binary (Main) and per test (Guard), throwaway path tables (Layout),
// child processes of the test binary itself (ReExec), made-up secrets with a log guard
// (Secrets), an environment guard (Env) and an audit of what a run created (RootsAudit).
//
// Nothing here reads or writes a system path. Every folder lies under the folder the test binary
// inherited as TMPDIR, except a Layout's RUN root when that folder is too long for socket paths:
// RUN is then a fresh private folder under /tmp (Layout, MaxSocketName).
package host

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

// Variables Main sets for the whole test binary (5.2.2 point 1).
const (
	envHome      = "HOME"
	envTmp       = "TMPDIR"
	envGoTmp     = "GOTMPDIR"
	envXDGConfig = "XDG_CONFIG_HOME"
	envXDGCache  = "XDG_CACHE_HOME"
	envXDGData   = "XDG_DATA_HOME"
)

// fuzzWorkerFlag marks a fuzzing worker process: it shares its coordinator's folders, which
// checks them itself.
const fuzzWorkerFlag = "-test.fuzzworker"

// privateDirs are the folders Main makes for one test binary; checked holds those that must be
// empty when the tests end.
type privateDirs struct {
	base    string
	home    string
	tmp     string
	gotmp   string
	xdg     string
	checked []string
}

// Main runs the tests of a package with a private HOME, TMPDIR, GOTMPDIR and XDG folders and
// fails the binary when a test left anything in any of them (KF-0290, REQ-RM-1058,
// REQ-TS-0003): the XDG folders are checked too, because os.UserCacheDir and os.UserConfigDir
// lead there, and a file written there would otherwise be removed unseen. Call it as the whole
// body of TestMain: func TestMain(m *testing.M) { host.Main(m) }.
func Main(m *testing.M) {
	os.Exit(run(m, os.Stderr))
}

func run(m *testing.M, out io.Writer) int {
	if isFuzzWorker(os.Args) {
		return m.Run()
	}
	if _, ok := os.LookupEnv(envPoint); ok {
		// A ReExec child: its point pipes (fds 3 and 4) must not reach a program it runs, or a
		// grandchild that outlives it keeps the pipe open and the parent's Wait never returns.
		syscall.CloseOnExec(pointWriteFD)
		syscall.CloseOnExec(pointAckFD)
	}
	dirs, err := makePrivate(inheritedTmp())
	if err != nil {
		fmt.Fprintf(out, "host.Main: %v\n", err)
		return 2
	}
	if err := dirs.export(); err != nil {
		fmt.Fprintf(out, "host.Main: %v\n", err)
		_ = os.RemoveAll(dirs.base)
		return 2
	}
	code := m.Run()
	left := leftovers(dirs.checked)
	for _, l := range left {
		fmt.Fprintf(out, "host.Main: left behind by the tests: %s\n", l)
	}
	if err := os.RemoveAll(dirs.base); err != nil {
		fmt.Fprintf(out, "host.Main: removing %s: %v\n", dirs.base, err)
		if code == 0 {
			code = 1
		}
	}
	if len(left) > 0 && code == 0 {
		code = 1
	}
	return code
}

func isFuzzWorker(args []string) bool {
	for _, a := range args[1:] {
		if a == fuzzWorkerFlag || strings.HasPrefix(a, fuzzWorkerFlag+"=") {
			return true
		}
	}
	return false
}

// inheritedTmp is the folder the binary was given: TMPDIR, else the system's temporary folder.
func inheritedTmp() string {
	return os.TempDir()
}

// makePrivate makes <base>/t<random>/{h,t,g,x/config,x/cache,x/data}. The names are short, so a
// test's RUN root (Layout) can stay under the private TMPDIR when the inherited folder is short;
// when it is not, Layout puts RUN under a short folder of its own (the 108-byte socket limit).
func makePrivate(parent string) (privateDirs, error) {
	base, err := os.MkdirTemp(parent, "t")
	if err != nil {
		return privateDirs{}, fmt.Errorf("making the private folder under %s: %w", parent, err)
	}
	d := privateDirs{
		base:  base,
		home:  filepath.Join(base, "h"),
		tmp:   filepath.Join(base, "t"),
		gotmp: filepath.Join(base, "g"),
		xdg:   filepath.Join(base, "x"),
	}
	d.checked = []string{d.home, d.tmp, d.gotmp, d.xdgDir("config"), d.xdgDir("cache"), d.xdgDir("data")}
	for _, p := range append([]string{d.xdg}, d.checked...) {
		if err := os.Mkdir(p, 0o700); err != nil {
			_ = os.RemoveAll(base)
			return privateDirs{}, fmt.Errorf("making %s: %w", p, err)
		}
	}
	return d, nil
}

func (d privateDirs) xdgDir(name string) string { return filepath.Join(d.xdg, name) }

func (d privateDirs) export() error {
	vars := [][2]string{
		{envHome, d.home}, {envTmp, d.tmp}, {envGoTmp, d.gotmp},
		{envXDGConfig, d.xdgDir("config")},
		{envXDGCache, d.xdgDir("cache")},
		{envXDGData, d.xdgDir("data")},
	}
	for _, kv := range vars {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			return fmt.Errorf("setting %s: %w", kv[0], err)
		}
	}
	return nil
}

// leftovers lists every file and folder below the given folders, with its size, sorted.
func leftovers(dirs []string) []string {
	var out []string
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				out = append(out, fmt.Sprintf("%s (unreadable: %v)", path, err))
				return nil
			}
			if path == dir {
				return nil
			}
			out = append(out, describe(path, e))
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func describe(path string, e fs.DirEntry) string {
	info, err := e.Info()
	if err != nil {
		return path
	}
	if e.IsDir() {
		return path + " (folder)"
	}
	return fmt.Sprintf("%s (%d bytes)", path, info.Size())
}
