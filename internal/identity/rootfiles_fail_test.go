package identity

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"nmb/internal/testbed/tier"
)

// asRoot: the permission bits do not bind root, so a permission case proves nothing there and
// the test skips with that reason after its tier.Need.
func asRoot() bool { return os.Geteuid() == 0 }

// rootSkipReason is the skip reason of the permission cases under root.
const rootSkipReason = "permission bits do not bind root"

// dropWrite takes the write bits off a test folder and gives its own mode back at cleanup, so
// the folder stays readable and searchable but nothing can be made in it.
func dropWrite(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	must(t, err)
	mode := info.Mode().Perm()
	must(t, os.Chmod(dir, mode&^0o222))
	t.Cleanup(func() { _ = os.Chmod(dir, mode) })
}

// TestBoxUIDUnreadableNativeKept (brief 6.3 "unreadable native not replaced", C01-R02): a native
// file the store may not read is unreadable (permission) on the real reader; no id, no event of
// a new id, and the file is left as it was.
func TestBoxUIDUnreadableNativeKept(t *testing.T) {
	tier.Need(t, tier.Unit)
	if asRoot() {
		t.Skip(rootSkipReason)
	}
	native, python, nativeDir, _ := roots(t)
	p := filepath.Join(nativeDir, uidFile)
	mustWrite(t, p, "nmb-k7q2-x9mf-3hwd\n")
	must(t, os.Chmod(p, 0))
	files := newFiles(t, native, python)
	if got := files.ReadNative(); got.State != Unreadable || got.Reason != whyPermission {
		t.Errorf("ReadNative = %+v, want unreadable (permission)", got)
	}
	if r := Resolve(files, writes, randomBytes()); r.Status != StatusUnreadable || r.ID != "" {
		t.Errorf("Resolve = %+v, want unreadable and no id", r)
	}
	must(t, os.Chmod(p, 0o600))
	if data, err := os.ReadFile(p); err != nil || string(data) != "nmb-k7q2-x9mf-3hwd\n" { // #nosec G304 -- the test's own file
		t.Errorf("the unreadable native file was changed: %q %v", data, err)
	}
}

// TestBoxUIDPythonUnreadable (brief 6.3 "Python-unreadable"): Python's file the store may not
// read is unreadable (permission); no id is made over it.
func TestBoxUIDPythonUnreadable(t *testing.T) {
	tier.Need(t, tier.Unit)
	if asRoot() {
		t.Skip(rootSkipReason)
	}
	native, python, nativeDir, pythonDir := roots(t)
	p := filepath.Join(pythonDir, uidFile)
	mustWrite(t, p, "nmb-0000-test-1\n")
	must(t, os.Chmod(p, 0))
	files := newFiles(t, native, python)
	if got := files.ReadPython(); got.State != Unreadable || got.Reason != whyPermission {
		t.Errorf("ReadPython = %+v, want unreadable (permission)", got)
	}
	if r := Resolve(files, writes, randomBytes()); r.Status != StatusUnreadable || r.ID != "" {
		t.Errorf("Resolve = %+v", r)
	}
	if entries, _ := os.ReadDir(nativeDir); len(entries) != 0 {
		t.Errorf("a native file was written: %v", entries)
	}
}

// TestBoxUIDWriteFails (brief 6.3 "write fails -> no id", REQ-RE-0169, KF-0296): a native
// folder the store cannot write gives write_failed, no new id, and nothing in the folder.
func TestBoxUIDWriteFails(t *testing.T) {
	tier.Need(t, tier.Unit)
	if asRoot() {
		t.Skip(rootSkipReason)
	}
	native, python, nativeDir, pythonDir := roots(t)
	dropWrite(t, nativeDir)
	files := newFiles(t, native, python)
	if r := Resolve(files, writes, randomBytes()); r.Status != StatusWriteFailed || r.ID != "" {
		t.Errorf("a new id: %+v, want write_failed and no id", r)
	}
	mustWrite(t, filepath.Join(pythonDir, uidFile), "nmb-0000-test-1")
	if r := Resolve(files, writes, randomBytes()); r.Status != StatusWriteFailed {
		t.Errorf("Python's id: %+v, want write_failed", r)
	}
	if entries, _ := os.ReadDir(nativeDir); len(entries) != 0 {
		t.Errorf("something was left in the folder: %v", entries)
	}
}

// TestWriteNativeCleansUp (F-04c 3.9.1): a failed rename (box_uid is a folder) removes the
// temporary file; a temporary name that exists already is not this write's and is never
// removed; the name is .<name>.<pid>.<random>.tmp.
func TestWriteNativeCleansUp(t *testing.T) {
	native, python, nativeDir, _ := roots(t)
	must(t, os.Mkdir(filepath.Join(nativeDir, uidFile), 0o750))
	mustWrite(t, filepath.Join(nativeDir, uidFile, "keep"), "x")
	if err := newFiles(t, native, python).WriteNative("nmb-k7q2-x9mf-3hwd"); err == nil {
		t.Errorf("a rename over a folder succeeded")
	}
	if entries, _ := os.ReadDir(nativeDir); len(entries) != 1 || entries[0].Name() != uidFile {
		t.Errorf("the temporary file was left: %v", entries)
	}

	native, python, nativeDir, _ = roots(t)
	// newFiles' random source starts 07 1e 00 07 1e 00 07 1e
	taken := filepath.Join(nativeDir, "."+uidFile+"."+strconv.Itoa(os.Getpid())+".071e00071e00071e.tmp")
	mustWrite(t, taken, "not this write's")
	if err := newFiles(t, native, python).WriteNative("nmb-k7q2-x9mf-3hwd"); err == nil {
		t.Errorf("O_EXCL did not refuse an existing temporary name")
	}
	if data, err := os.ReadFile(taken); err != nil || string(data) != "not this write's" { // #nosec G304 -- the test's own file
		t.Errorf("a file this write did not create was removed or changed: %q %v", data, err)
	}
}

// TestWriteNativeNoRandom: without a random source the write fails with an error, never a panic.
func TestWriteNativeNoRandom(t *testing.T) {
	native, python, _, _ := roots(t)
	files := newFiles(t, native, python)
	files.Random = nil
	if err := files.WriteNative("nmb-k7q2-x9mf-3hwd"); err == nil {
		t.Errorf("no random source: no error")
	}
}

// TestReadReplacedAfterLook (O-F04-429, C01-R06): a file swapped between the look (Lstat) and
// the open is refused: the opened file must be the one looked at.
func TestReadReplacedAfterLook(t *testing.T) {
	native, python, nativeDir, _ := roots(t)
	mustWrite(t, filepath.Join(nativeDir, uidFile), "nmb-k7q2-x9mf-3hwd")
	mustWrite(t, filepath.Join(nativeDir, "other"), "nmb-0000-test-1")
	files := newFiles(t, native, python)
	files.afterLook = func() { must(t, os.Rename(filepath.Join(nativeDir, "other"), filepath.Join(nativeDir, uidFile))) }
	if got := files.ReadNative(); got.State != Unreadable || got.Reason != whyIO {
		t.Errorf("ReadNative = %+v, want unreadable (io)", got)
	}
}

// TestStatusValuesMatchCodes: the status values and the reasons of box_uid_replaced are the lists
// box_uid_status and box_uid_replaced_reason of spec/config/codes.json.
func TestStatusValuesMatchCodes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "spec", "config", "codes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var codes struct {
		Lists map[string][]string `json:"lists"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&codes); err != nil {
		t.Fatal(err)
	}
	status := []string{StatusOK, StatusCreated, StatusMigrated, StatusPythonFile, StatusPythonSide, StatusUnreadable,
		StatusReplaced, StatusWriteFailed, StatusWaiting}
	reasons := []string{ReasonFormat, ReasonLength, ReasonCharset}
	if !slices.Equal(codes.Lists["box_uid_status"], status) || !slices.Equal(codes.Lists["box_uid_replaced_reason"], reasons) {
		t.Errorf("codes.json %v %v, the package %v %v", codes.Lists["box_uid_status"], codes.Lists["box_uid_replaced_reason"],
			status, reasons)
	}
}

// FuzzBoxUIDRead fuzzes the reader of either box id file on a real file (review round 1): any
// content gives present with exactly those bytes (at most 64) or unreadable too_large; it never
// panics.
func FuzzBoxUIDRead(f *testing.F) {
	for _, s := range []string{"nmb-k7q2-x9mf-3hwd\n", "", "\xff\xfe", string(bytes.Repeat([]byte("a"), 65))} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		if err := os.WriteFile(filepath.Join(dir, uidFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
		files := RootFiles{Native: root, NativeName: uidFile, NativeOwners: []uint32{ownUID(t)}}
		got := files.ReadNative()
		switch {
		case len(data) > MaxFileBytes && (got.State != Unreadable || got.Reason != whyTooLarge):
			t.Fatalf("%d bytes: %+v", len(data), got)
		case len(data) <= MaxFileBytes && (got.State != Present || !bytes.Equal(got.Data, data)):
			t.Fatalf("%q: %+v", data, got)
		}
	})
}
