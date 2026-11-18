package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runModule runs the check on a planted module and returns the exit code and the output.
func runModule(t *testing.T, allow []byte, files map[string]string) (int, string) {
	t.Helper()
	dir := writeModule(t, allow, files)
	var out, errs bytes.Buffer
	rc := run([]string{dir}, &out, &errs)
	return rc, out.String() + errs.String()
}

// TestNameBuiltAtCompileTime (review round 1 of C-01c, O-F04-198): a name the compiler builds
// is a name the code says. A constant exported by the store's package and used elsewhere, a
// concatenation of constants, the parts of the name handed to fmt.Sprintf or strings.Join, a
// byte or rune slice of constant characters, the Python entries of the path table and a go:embed
// file that holds the path are all findings in a package outside the allow-list.
func TestNameBuiltAtCompileTime(t *testing.T) {
	cases := map[string]map[string]string{
		"exported constant of the store": {
			"internal/config/entry.go":   "package config\n\nconst EntryID = \"CONFIG/nmb.conf\"\n",
			"internal/usbimport/open.go": "package usbimport\n\nimport \"nmb/internal/config\"\n\nfunc Path(file func(string) string) string { return file(config.EntryID) }\n",
		},
		"concatenated constant": {
			"internal/usbimport/open.go": "package usbimport\n\nimport \"os\"\n\nconst name = \"nmb\" + \".conf\"\n\nfunc Open(dir string) { _, _ = os.OpenFile(dir+\"/\"+name, os.O_RDWR, 0) }\n",
		},
		"parts for Sprintf": {
			"internal/usbimport/open.go": "package usbimport\n\nimport \"fmt\"\n\nfunc Name() string { return fmt.Sprintf(\"%s.%s\", \"nmb\", \"conf\") }\n",
		},
		"parts for Join": {
			"internal/usbimport/open.go": "package usbimport\n\nimport \"strings\"\n\nfunc Name() string { return strings.Join([]string{\"nmb\", \"conf\"}, \".\") }\n",
		},
		"byte slice": {
			"internal/usbimport/open.go": "package usbimport\n\nfunc Name() string { return string([]byte{'n', 'm', 'b', '.', 'c', 'o', 'n', 'f'}) }\n",
		},
		"python entry": {
			"internal/usbimport/open.go": "package usbimport\n\nconst entry = \"python.conf\"\n",
		},
		"python lock entry": {
			"internal/usbimport/open.go": "package usbimport\n\nconst lock = \"python.conf.lock\"\n",
		},
		"go:embed": {
			"internal/usbimport/names.txt": "/etc/nmb/nmb.conf\n",
			"internal/usbimport/open.go":   "package usbimport\n\nimport _ \"embed\"\n\n//go:embed names.txt\nvar names string\n",
		},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			rc, out := runModule(t, realAllowList(t), files)
			if rc != 1 || !strings.Contains(out, "internal/usbimport/open.go:") {
				t.Errorf("exit %d, want 1 with a finding in internal/usbimport/open.go:\n%s", rc, out)
			}
		})
	}
}

// TestNoFindingForOtherNames: the parts in two files, a name only in a comment, other
// configuration files and the store's own constant are not findings.
func TestNoFindingForOtherNames(t *testing.T) {
	rc, out := runModule(t, realAllowList(t), map[string]string{
		"internal/a/a.go":          "package a\n\nconst prog = \"nmb\"\n",
		"internal/b/b.go":          "package b\n\nconst ext = \"conf\"\n",
		"internal/c/c.go":          "package c\n\n// nmb.conf is the store's.\nconst x = \"dnsmasq.conf\" + \"hostapd.conf\"\n",
		"internal/config/entry.go": "package config\n\nconst EntryID = \"CONFIG/nmb.conf\"\n",
	})
	if rc != 0 {
		t.Errorf("exit %d, want 0:\n%s", rc, out)
	}
}

// TestReadOpenerMayNotWrite (F-04a 6.3 T-30: no package other than C-01 opens the file for
// writing): a read-only opener's file that names the entry and holds a write flag or a write
// call is a finding; the same package reading only is not.
func TestReadOpenerMayNotWrite(t *testing.T) {
	allow := mutateAllow(t, func(d map[string]any) { opener(d, 2)["package"] = "nmb/internal/bootsync" })
	read := "package bootsync\n\nimport \"os\"\n\nfunc Read(r *os.Root) { _, _ = r.Open(\"CONFIG/nmb.conf\") }\n"
	if rc, out := runModule(t, allow, map[string]string{"internal/bootsync/read.go": read}); rc != 0 {
		t.Errorf("a read-only opener that reads: exit %d\n%s", rc, out)
	}
	for name, text := range map[string]string{
		"flag":   "package bootsync\n\nimport sys \"os\"\n\nfunc Open(r *sys.Root) { _, _ = r.OpenFile(\"CONFIG/nmb.conf\", sys.O_RDWR, 0) }\n",
		"create": "package bootsync\n\nimport \"os\"\n\nconst e = \"CONFIG/nmb.conf\"\n\nfunc Put(r *os.Root) { _, _ = r.Create(e) }\n",
		"rename": "package bootsync\n\nimport \"os\"\n\nfunc Put(dir string) { _ = os.Rename(dir+\"/x\", dir+\"/nmb.conf\") }\n",
	} {
		rc, out := runModule(t, allow, map[string]string{"internal/bootsync/write.go": text})
		if rc != 1 || !strings.Contains(out, "internal/bootsync/write.go:") || !strings.Contains(out, "read-only") {
			t.Errorf("%s: exit %d, want 1 with a read-only finding:\n%s", name, rc, out)
		}
	}
}

// TestEntryOfOwnRowsOnly (O-F04-199: one entry per opener): an allowed package names only the
// entries of its own rows.
func TestEntryOfOwnRowsOnly(t *testing.T) {
	rc, out := runModule(t, realAllowList(t), map[string]string{
		"internal/config/py.go": "package config\n\nconst py = \"python.conf\"\n",
	})
	if rc != 1 || !strings.Contains(out, "internal/config/py.go:3") {
		t.Errorf("exit %d, want 1 with a finding in internal/config/py.go:\n%s", rc, out)
	}
}

// TestUntrackedOutputSkipped (review round 1, gate): the gate's and the build's output folders
// (build/, dist/: git-ignored, the go command's work folders live there during a gate run) are
// not part of the tree; a leftover or unreadable folder there changes nothing.
func TestUntrackedOutputSkipped(t *testing.T) {
	dir := writeModule(t, realAllowList(t), map[string]string{
		"build/gate/x/hermetic.abc/tmp/leftover/internal/foo/foo.go": goFile("foo", `"/etc/nmb/nmb.conf"`),
		"dist/linux-amd64/x/x.go":                                    goFile("x", `"nmb.conf"`),
	})
	locked := filepath.Join(dir, "build", "gate", "y", "locked")
	if err := os.MkdirAll(locked, 0o750); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(locked)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, info.Mode().Perm()) })
	var out, errs bytes.Buffer
	if rc := run([]string{dir}, &out, &errs); rc != 0 {
		t.Errorf("exit %d, want 0:\n%s%s", rc, out.String(), errs.String())
	}
}

// FuzzParseAllowList fuzzes the reader of the allow-list (review round 1): any input is refused
// or gives a list whose rows keep the rules (one store package writes; every row names one of
// the entries); it never panics.
func FuzzParseAllowList(f *testing.F) {
	f.Add(realAllowList(f))
	f.Add([]byte(`{"$schema":"meta/file-openers.schema.json","format":1,"entries":["a"],"names":["b"],"openers":[]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := ParseAllowList(data)
		if err != nil {
			return
		}
		store := ""
		for _, o := range a.Openers {
			if !slices.Contains(a.Entries, o.Entry) || (o.Mode == modeWrite && (o.Owner != writerOwner || (store != "" && store != o.Package))) {
				t.Fatalf("a row against the rules: %+v", o)
			}
			if o.Mode == modeWrite {
				store = o.Package
			}
		}
		if store == "" {
			t.Fatalf("no store row")
		}
	})
}
