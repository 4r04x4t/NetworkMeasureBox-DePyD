package identity

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

const uidFile = "box_uid"

// roots gives a native folder and a Python folder under the test's STATE root.
func roots(t *testing.T) (native, python *os.Root, nativeDir, pythonDir string) {
	t.Helper()
	p := host.Layout(t)
	state, err := p.Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	nativeDir, pythonDir = filepath.Join(state, "identity"), filepath.Join(state, "python-lib")
	for _, d := range []string{nativeDir, pythonDir} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	native, err = os.OpenRoot(nativeDir)
	if err != nil {
		t.Fatal(err)
	}
	python, err = os.OpenRoot(pythonDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = native.Close(); _ = python.Close() })
	return native, python, nativeDir, pythonDir
}

func newFiles(t *testing.T, native, python *os.Root) RootFiles {
	t.Helper()
	return RootFiles{Native: native, NativeName: uidFile, NativeOwners: []uint32{ownUID(t)}, Python: python,
		PythonName: uidFile, PythonOwners: []uint32{ownUID(t), 0}, Random: bytes.NewReader(bytes.Repeat([]byte{7, 30, 0}, 64))}
}

// TestBoxUIDFileWritten (T-13, REQ-RE-0169): a generated id is written once as one line, mode
// 0644 with any umask, no temporary file is left, and the next start keeps it.
func TestBoxUIDFileWritten(t *testing.T) {
	native, python, nativeDir, _ := roots(t)
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	files := newFiles(t, native, python)
	r := Resolve(files, writes, randomBytes())
	if r.Status != StatusCreated || r.ID == "" {
		t.Fatalf("first start: %+v", r)
	}
	data, err := native.ReadFile(uidFile)
	info, _ := native.Stat(uidFile)
	if err != nil || string(data) != r.ID+"\n" || info.Mode().Perm() != 0o644 {
		t.Errorf("file %q %v mode %v", data, err, info.Mode())
	}
	entries, _ := os.ReadDir(nativeDir)
	if len(entries) != 1 {
		t.Errorf("a temporary file was left: %v", entries)
	}
	again := Resolve(files, writes, bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
	if again.ID != r.ID || again.Status != StatusOK {
		t.Errorf("second start made another id: %+v", again)
	}
}

// TestBoxUIDTakenFromPython (T-13, O-F04-190): Python's accepted id becomes the native file;
// Python's file is never changed.
func TestBoxUIDTakenFromPython(t *testing.T) {
	native, python, _, pythonDir := roots(t)
	mustWrite(t, filepath.Join(pythonDir, uidFile), "nmb-0000-test-1\n")
	files := newFiles(t, native, python)
	files.PythonOwners = []uint32{ownUID(t), 0}
	r := Resolve(files, writes, randomBytes())
	if r.ID != "nmb-0000-test-1" || r.Status != StatusMigrated || len(r.Events) != 0 {
		t.Fatalf("%+v", r)
	}
	if data, _ := native.ReadFile(uidFile); string(data) != "nmb-0000-test-1\n" {
		t.Errorf("native file %q", data)
	}
	if data, _ := python.ReadFile(uidFile); string(data) != "nmb-0000-test-1\n" {
		t.Errorf("Python's file was changed: %q", data)
	}
}

// TestBoxUIDPythonLinkRefused (identity/python-id-link-refused, O-F04-190, O-F04-429): a
// symlink (also one pointing inside the folder), a hard link, a FIFO, a file over 64 bytes and a
// file of another owner are unreadable, each for its own reason; no id is generated over them.
func TestBoxUIDPythonLinkRefused(t *testing.T) {
	cases := map[string]struct {
		plant  func(t *testing.T, dir string)
		owners func(t *testing.T) []uint32
		reason string
	}{
		"symlink": {func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, "real"), "nmb-0000-test-1")
			must(t, os.Symlink("real", filepath.Join(dir, uidFile)))
		}, nil, whySymlink},
		"hard link": {func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, "real"), "nmb-0000-test-1")
			must(t, os.Link(filepath.Join(dir, "real"), filepath.Join(dir, uidFile)))
		}, nil, whyLinks},
		"fifo": {func(t *testing.T, dir string) { must(t, syscall.Mkfifo(filepath.Join(dir, uidFile), 0o600)) }, nil, whyNotRegular},
		"too large": {func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, uidFile), "nmb-0000-test-1"+strings.Repeat(" ", MaxFileBytes))
		}, nil, whyTooLarge},
		"other owner": {func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, uidFile), "nmb-0000-test-1") },
			func(t *testing.T) []uint32 { return []uint32{ownUID(t) + 1} }, whyOwner},
		"no owner list": {func(t *testing.T, dir string) { mustWrite(t, filepath.Join(dir, uidFile), "nmb-0000-test-1") },
			func(*testing.T) []uint32 { return nil }, whyOwner},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			native, python, nativeDir, pythonDir := roots(t)
			files := newFiles(t, native, python)
			tc.plant(t, pythonDir)
			if tc.owners != nil {
				files.PythonOwners = tc.owners(t)
			}
			if got := files.ReadPython(); got.State != Unreadable || got.Reason != tc.reason {
				t.Errorf("ReadPython = %+v, want unreadable (%s)", got, tc.reason)
			}
			r := Resolve(files, writes, randomBytes())
			if r.Status != StatusUnreadable || r.ID != "" {
				t.Errorf("%+v", r)
			}
			if _, err := os.Lstat(filepath.Join(nativeDir, uidFile)); err == nil {
				t.Errorf("a native id was written over an unreadable Python file")
			}
		})
	}
}

// TestBoxUIDNativeSymlinkInside: a native box_uid that is a link to a file inside the folder is
// refused for being a link, never followed (C01-R06).
func TestBoxUIDNativeSymlinkInside(t *testing.T) {
	native, python, nativeDir, _ := roots(t)
	mustWrite(t, filepath.Join(nativeDir, "real"), "nmb-k7q2-x9mf-3hwd")
	must(t, os.Symlink("real", filepath.Join(nativeDir, uidFile)))
	files := newFiles(t, native, python)
	if got := files.ReadNative(); got.State != Unreadable || got.Reason != whySymlink {
		t.Errorf("ReadNative = %+v, want unreadable (symlink)", got)
	}
	if r := Resolve(files, writes, randomBytes()); r.Status != StatusUnreadable {
		t.Errorf("%+v", r)
	}
}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

// ownUID is the test process's user id as the owner type of RootFiles.
func ownUID(t testing.TB) uint32 {
	t.Helper()
	uid := os.Getuid()
	if uid < 0 || int64(uid) > math.MaxUint32-1 {
		t.Fatalf("user id %d", uid)
	}
	return uint32(uid) // #nosec G115 -- checked above
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
