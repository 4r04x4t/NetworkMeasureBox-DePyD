//go:build !router

package maint

import (
	"strings"
	"syscall"
	"testing"
)

// TestReadOnlyImage (SMALLGAPS e): an ostree/composefs root (mounted read-only, always full),
// erofs and squashfs are read-only images, skipped by the self test; a writable folder that is
// nearly full still warns, a roomy one passes.
func TestReadOnlyImage(t *testing.T) {
	full := func(typ int64, flags int64) *syscall.Statfs_t {
		st := &syscall.Statfs_t{Bsize: 4096, Blocks: 1000, Bavail: 0}
		st.Type, st.Flags = typeOf(typ), typeOf(flags)
		return st
	}
	for name, st := range map[string]*syscall.Statfs_t{
		"erofs": full(erofsMagic, 0), "squashfs": full(squashfsMagic, 0),
	} {
		d := diskOf("/", st)
		if !d.ReadOnly || diskVerdict(d) != Skip || diskDetail(d) != "read_only_image" {
			t.Errorf("%s: %+v %s", name, d, diskVerdict(d))
		}
	}
	if sandboxBind := diskOf("/var", full(0x9123683e, stRdonly)); sandboxBind.ReadOnly { // btrfs bound ro by ProtectSystem
		t.Errorf("a read-only bind is not an image: %+v", sandboxBind)
	}
	nearlyFull := diskOf("/var/lib/nmbd", &syscall.Statfs_t{Bsize: 4096, Blocks: 1000, Bavail: 50})
	roomy := diskOf("/var", &syscall.Statfs_t{Bsize: 4096, Blocks: 1000, Bavail: 900})
	if nearlyFull.ReadOnly || diskVerdict(nearlyFull) != Warn || diskVerdict(roomy) != Pass ||
		!strings.HasPrefix(diskDetail(roomy), "free_pct=90 ") {
		t.Fatalf("%+v %+v", nearlyFull, roomy)
	}
}

// TestDiskPathsHaveData: the writable data folders are judged (the owner's /var and nmbd's).
func TestDiskPathsHaveData(t *testing.T) {
	for _, p := range []string{"/var", "/var/lib/nmbd"} {
		if !strings.Contains(strings.Join(diskPaths(), " "), p) {
			t.Errorf("%s not checked", p)
		}
	}
}

// TestMountReadOnly (G3d): the ostree laptop's root is an overlay mounted "ro" over a composefs
// lower; whatever the type, a read-only mount is a read-only image. A writable mount below it
// (/var) and a bind remounted ro below a writable one are judged by their own line.
func TestMountReadOnly(t *testing.T) {
	mi := []byte(`77 1 0:38 / / ro,relatime shared:1 - overlay composefs ro,seclabel,lowerdir+=/run/ostree/.private/cfsroot-lower
70 77 259:3 /ostree/deploy/default/var /var rw,relatime shared:4 - btrfs /dev/nvme0n1p3 rw,seclabel
71 70 259:3 /x /var/lib/nmbd rw,relatime - btrfs /dev/nvme0n1p3 ro
72 70 259:3 /y /var/logs rw,relatime - btrfs /dev/nvme0n1p3 rw
90 70 259:3 /z /var/sandboxed ro,nosuid,nodev,relatime - btrfs /dev/nvme0n1p3 rw,seclabel
bad line
`)
	for p, want := range map[string]bool{"/": true, "/usr": true, "/var": false, "/var/log": false,
		"/var/lib/nmbd": true, "/var/logs/x": false, "/var/sandboxed/x": false, "/variable": true} {
		if got := mountReadOnly(mi, p); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
	if mountReadOnly(nil, "/") {
		t.Error("no mountinfo is not read-only")
	}
}
