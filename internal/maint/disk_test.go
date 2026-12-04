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
		"composefs root": full(0x794c7630, stRdonly), "erofs": full(erofsMagic, 0), "squashfs": full(squashfsMagic, 0),
	} {
		d := diskOf("/", st)
		if !d.ReadOnly || diskVerdict(d) != Skip || diskDetail(d) != "read_only_image" {
			t.Errorf("%s: %+v %s", name, d, diskVerdict(d))
		}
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
