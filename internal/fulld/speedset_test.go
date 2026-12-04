//go:build !router

package fulld

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/speed/cloudflare"
	"nmb/internal/speed/fastcom"
	"nmb/internal/speed/librespeed"
	"nmb/internal/speed/rtr"
)

// M04C-R10: speedRun gives iPerf3 and the set with LibreSpeed and Fast.com, made from the settings, with its
// bounds from the engine package; iPerf3's resolver stays as it was (nil); names resolve
// through resolv.conf's servers and none is an error.
func TestSpeedRunWiresEngineSet(t *testing.T) {
	rd := speedRun(func() (*debug.BuildInfo, bool) { return nil, false }, StateOpener{}, nil)
	if rd.Engine == nil || rd.Resolve != nil || len(rd.General.Engines) != 5 || rd.General.Lookup == nil {
		t.Fatalf("deps %+v", rd)
	}
	if r := rd.General.Engines[0]; r.Code != rtr.Code || r.Version != rtr.EngineVersion {
		t.Fatalf("rtr maker %+v", r)
	}
	m := rd.General.Engines[1]
	st := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
	e, err := m.Make(st)
	if err != nil || e.Code() != librespeed.Code || m.Code != librespeed.Code || m.Version != librespeed.EngineVersion {
		t.Fatalf("maker %v %v", e, err)
	}
	if d, o := m.Bounds(st); d != librespeed.RunBound(librespeed.FromSettings(st.Speedtest.LibreSpeed)) || o == 0 {
		t.Fatalf("bounds %v %d", d, o)
	}
	f := rd.General.Engines[2]
	if fe, err := f.Make(st); err != nil || fe.Code() != fastcom.Code || f.Code != fastcom.Code || f.Version != fastcom.EngineVersion {
		t.Fatalf("fastcom maker %v %v", fe, err)
	}
	if d, o := f.Bounds(st); d != fastcom.RunBound() || o != fastcom.Overshoot() {
		t.Fatalf("fastcom bounds %v %d", d, o)
	}
	c := rd.General.Engines[4]
	ce, err := c.Make(st)
	if err != nil || ce.Code() != cloudflare.Code || c.Code != cloudflare.Code || c.Version != cloudflare.EngineVersion {
		t.Fatalf("cloudflare maker %v %v", ce, err)
	}
	if d, o := c.Bounds(st); d != cloudflare.RunBound() || o == 0 {
		t.Fatalf("cloudflare bounds %v %d", d, o)
	}
	dir := t.TempDir()
	rc := filepath.Join(dir, "resolv.conf")
	if err := os.WriteFile(rc, []byte("# none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := netx.SystemSources()
	src.ResolvConf = rc
	if _, err := lookup(src)(context.Background(), "ip4", "example.invalid"); !errors.Is(err, netx.ErrNoNameserver) {
		t.Fatalf("lookup without a server: %v", err)
	}
}
