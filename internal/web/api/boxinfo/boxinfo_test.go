//go:build !router

package boxinfo

import (
	"context"
	"net/http"
	tclock "nmb/internal/testbed/clock"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}

func fakeFiles(t *testing.T) Files {
	root := t.TempDir()
	f := Files{Proc: filepath.Join(root, "proc"), Sys: filepath.Join(root, "sys"), Etc: filepath.Join(root, "etc")}
	put(t, f.Proc, "sys/kernel/hostname", "nmb-pi\n")
	put(t, f.Proc, "sys/kernel/osrelease", "6.8.0-1012-raspi\n")
	put(t, f.Proc, "device-tree/model", "Raspberry Pi 4 Model B Rev 1.5\x00")
	put(t, f.Proc, "meminfo", "MemTotal:        3884136 kB\nMemFree:  100 kB\nMemAvailable:    2000000 kB\nBogus: x kB\n")
	put(t, f.Proc, "uptime", "12345.67 40000.00\n")
	put(t, f.Etc, "os-release", "NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 26.04 LTS\"\n")
	put(t, f.Sys, "class/thermal/thermal_zone0/type", "acpitz\n")
	put(t, f.Sys, "class/thermal/thermal_zone0/temp", "30000\n")
	put(t, f.Sys, "class/thermal/thermal_zone1/type", "cpu-thermal\n")
	put(t, f.Sys, "class/thermal/thermal_zone1/temp", "47234\n")
	return f
}

func TestReaders(t *testing.T) {
	f := fakeFiles(t)
	if got := f.Hostname(); got != "nmb-pi" {
		t.Errorf("hostname %q", got)
	}
	if got := f.Kernel(); got != "6.8.0-1012-raspi" {
		t.Errorf("kernel %q", got)
	}
	if got := f.Model(); got != "Raspberry Pi 4 Model B Rev 1.5" {
		t.Errorf("model %q", got)
	}
	if got := f.OS(); got != "Ubuntu 26.04 LTS" {
		t.Errorf("os %q", got)
	}
	total, avail := f.Memory()
	if total == nil || *total != 3884136*1024 || avail == nil || *avail != 2000000*1024 {
		t.Errorf("memory %v %v", total, avail)
	}
	if up := f.Uptime(); up == nil || *up != 12345 {
		t.Errorf("uptime %v", up)
	}
	if c := f.CPUTemp(); c == nil || *c != 47.2 {
		t.Errorf("cpu temp %v, want the cpu-thermal zone's 47.2", c)
	}
}

func TestReadersMissingAndHostile(t *testing.T) {
	f := Files{Proc: t.TempDir(), Sys: t.TempDir(), Etc: t.TempDir()}
	if f.Hostname() != "" || f.Model() != "" || f.OS() != "" || f.Kernel() != "" || f.Uptime() != nil || f.CPUTemp() != nil {
		t.Error("a missing file must give an empty fact")
	}
	if a, b := f.Memory(); a != nil || b != nil {
		t.Error("memory without meminfo")
	}
	// DMI on a PC: vendor and product; a placeholder is no model.
	put(t, f.Sys, "class/dmi/id/sys_vendor", "LENOVO\n")
	put(t, f.Sys, "class/dmi/id/product_name", "ThinkPad\tT14\x1b[31m\n")
	if got := f.Model(); got != "LENOVO ThinkPad T14[31m" {
		t.Errorf("dmi model %q", got)
	}
	put(t, f.Sys, "class/dmi/id/product_name", "To be filled by O.E.M.\n")
	if got := f.Model(); got != "LENOVO" {
		t.Errorf("placeholder model %q", got)
	}
	put(t, f.Proc, "sys/kernel/hostname", strings.Repeat("x", 1000))
	if got := f.Hostname(); len(got) != maxText {
		t.Errorf("long text not cut: %d", len(got))
	}
	// a zone that is not the CPU's is not guessed; an absurd reading is dropped
	put(t, f.Sys, "class/thermal/thermal_zone0/type", "battery\n")
	put(t, f.Sys, "class/thermal/thermal_zone0/temp", "30000\n")
	put(t, f.Sys, "class/thermal/thermal_zone1/type", "x86_pkg_temp\n")
	put(t, f.Sys, "class/thermal/thermal_zone1/temp", "999999\n")
	if c := f.CPUTemp(); c != nil {
		t.Errorf("cpu temp %v, want none", *c)
	}
	put(t, f.Proc, "uptime", "-5 1\n")
	if f.Uptime() != nil {
		t.Error("negative uptime taken")
	}
}

func TestDisk(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.db", strings.Repeat("x", 1000))
	put(t, dir, "sub/b", strings.Repeat("y", 24))
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	d := DiskOf(dir)
	if d == nil || d.TotalBytes <= 0 || d.FreeBytes < 0 || d.FolderBytes == nil || *d.FolderBytes != 1024 {
		t.Fatalf("disk %+v", d)
	}
	if DiskOf(filepath.Join(dir, "none")) != nil {
		t.Error("a missing folder must give no disk")
	}
}

func TestCacheAndRoute(t *testing.T) {
	calls := 0
	clk := tclock.New(time.UnixMilli(1000), time.UTC)
	a, err := New(Deps{Gather: func(context.Context) Info { calls++; return Info{Name: "box"} }, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	first := a.Get(context.Background())
	if first.Addresses == nil || first.Services == nil || first.GeneratedTS != 1000 {
		t.Errorf("lists must be [] and ts set: %+v", first)
	}
	clk.Advance(9 * time.Second)
	a.Get(context.Background())
	if calls != 1 {
		t.Errorf("gathered %d times within the cache time", calls)
	}
	clk.Advance(2 * time.Second)
	a.Get(context.Background())
	if calls != 2 {
		t.Errorf("gathered %d times after the cache time", calls)
	}
	clk.StepWall(-time.Minute) // the wall clock stepped back: gather again
	a.Get(context.Background())
	if calls != 3 {
		t.Errorf("gathered %d times after a step back", calls)
	}
	var r reg
	if err := a.Register(&r); err != nil || len(r) != 1 || r[0].Role != server.RoleOwner || r[0].ID != RouteInfo || r[0].Method != http.MethodGet {
		t.Fatalf("routes %+v %v", r, err)
	}
	if _, err := New(Deps{}); err == nil {
		t.Error("New without parts")
	}
}

type reg []server.Route

func (r *reg) Register(rt server.Route) error { *r = append(*r, rt); return nil }
