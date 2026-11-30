package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// writeOps records every name opened for writing or created, and every rename target.
type writeOps struct{ *orderOps }

func (w writeOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	if flags&(syscall.O_WRONLY|syscall.O_RDWR|syscall.O_CREAT|syscall.O_TRUNC) != 0 {
		w.add("open-write " + w.name(dirfd) + " " + name)
	}
	return w.orderOps.Openat(dirfd, name, flags, mode)
}

func (w writeOps) Unlinkat(dirfd int, name string) error {
	w.add("unlink " + w.name(dirfd) + " " + name)
	return w.orderOps.Unlinkat(dirfd, name)
}

// ownName reports whether a name the store wrote is one of its own (REQ-TS-0098): nmb.conf and
// its temporary files in CONFIG, kept versions and their temporary files in the versions folder.
var ownName = map[string]*regexp.Regexp{
	"conf": regexp.MustCompile(`^(nmb\.conf|\.nmb\.conf\.[0-9]+\.[0-9a-f]+\.tmp)$`),
	"ver":  regexp.MustCompile(`^\.?nmb\.conf\.[^/]+$`),
}

// TestRecorderOnlyOwnPaths: across Open, several saves, a refused save and Versions, the store
// opens for writing, renames onto or removes only its own names in its own two folders
// (REQ-TS-0098, REQ-CL-0236). The lock file is opened by fsdir.go with O_NOFOLLOW below the same
// CONFIG descriptor and is named nmb.conf.lock (checked by TestLockSymlinkNotFollowed).
func TestRecorderOnlyOwnPaths(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	rec := writeOps{newOrderOps()}
	opts := b.options()
	opts.Ops = rec
	opts.MaxVersions = 2
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []string{"8081", "8082", "8083", "bad"} {
		_, _ = s.Writer("api").Update(t.Context(), []Change{{Key: "web.port", Op: OpSet, Value: port}})
	}
	if _, err := s.Versions(); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	log := rec.entries()
	seen := 0
	for _, e := range log {
		f := strings.Fields(e)
		var dir, name string
		switch f[0] {
		case "open-write", "unlink":
			dir, name = f[1], f[2]
		case "rename":
			dir, name = f[4], f[2]
		default:
			continue
		}
		seen++
		switch dir {
		case "dir:" + b.confDir:
			if !ownName["conf"].MatchString(name) {
				t.Errorf("wrote %q in CONFIG", name)
			}
		case "dir:" + b.verDir:
			if !ownName["ver"].MatchString(name) {
				t.Errorf("wrote %q in the versions folder", name)
			}
		default:
			t.Errorf("wrote %q in %q", name, dir)
		}
	}
	if seen < 6 {
		t.Fatalf("only %d writing calls recorded:\n%s", seen, strings.Join(log, "\n"))
	}
}

// TestPathFromPathsOnly and TestNoEnvironmentNoFlag: the store's product code takes every path
// from Options (the path table) and nothing from the environment or the command line: no path
// literal, no filepath.Join on a root name, no os.Getenv, no flag parsing (REQ-RM-1278,
// REQ-PP-0045, F-04a 3.1).
func TestPathFromPathsOnly(t *testing.T) {
	bad := []*regexp.Regexp{
		regexp.MustCompile(`"/(etc|var|run|boot|tmp|home|usr|opt|srv|mnt|media|proc|sys|dev)(/|")`),
		regexp.MustCompile(`filepath\.Join\(`), regexp.MustCompile(`os\.(Getenv|LookupEnv|Environ)\(`),
		regexp.MustCompile(`"flag"`), regexp.MustCompile(`os\.Args`),
	}
	dirs := []string{".", "ini", "mask", "value", "migrate", filepath.Join("..", "pwhash")}
	files := 0
	for _, d := range dirs {
		names, err := filepath.Glob(filepath.Join(d, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if !strings.HasSuffix(n, "_test.go") {
				files++
				scanSource(t, n, bad)
			}
		}
	}
	if files < 15 {
		t.Fatalf("only %d source files scanned", files)
	}
}

// scanSource reports each match of bad in the file n.
func scanSource(t *testing.T, n string, bad []*regexp.Regexp) {
	t.Helper()
	src, err := os.ReadFile(n) // #nosec G304 -- a source file of this package tree
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range bad {
		if loc := re.FindIndex(src); loc != nil {
			t.Errorf("%s: %q", n, src[loc[0]:loc[1]])
		}
	}
}

// TestNoEnvironmentNoFlag: the environment does not move the store: with HOME, TMPDIR and an
// NMB_CONFIG set to another folder, the store reads and writes only the folder of Options.
func TestNoEnvironmentNoFlag(t *testing.T) {
	b := newBed(t)
	other := t.TempDir()
	for _, k := range []string{"HOME", "TMPDIR", "NMB_CONFIG", "NMB_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		t.Setenv(k, other)
	}
	b.write("[web]\nport = 8080\n")
	s := b.open()
	if _, err := s.Writer("api").Update(t.Context(), []Change{{Key: "web.port", Op: OpSet, Value: "8081"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.read(), "8081") {
		t.Fatal("the save did not reach the folder of Options")
	}
	if left, _ := os.ReadDir(other); len(left) != 0 {
		t.Fatalf("the store wrote into the environment's folder: %v", left)
	}
}
