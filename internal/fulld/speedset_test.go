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
	"nmb/internal/speed/ndt7"
	"nmb/internal/speed/rtr"
	"nmb/internal/speed/runner"
)

// M04C-R10: speedRun gives iPerf3 and the set with LibreSpeed and Fast.com, made from the settings, with its
// bounds from the engine package; iPerf3's resolver is set (LOGFIX 7c: nil made every named
// server dns_failed); names resolve through resolv.conf's servers and none is an error.
func TestSpeedRunWiresEngineSet(t *testing.T) {
	rd := speedRun(func() (*debug.BuildInfo, bool) { return nil, false }, StateOpener{}, nil)
	if rd.Engine == nil || rd.Resolve == nil || len(rd.General.Engines) != 6 || rd.General.Lookup == nil {
		t.Fatalf("deps %+v", rd)
	}
	if r := rd.General.Engines[0]; r.Code != rtr.Code || r.Version != rtr.EngineVersion {
		t.Fatalf("rtr maker %+v", r)
	}
	st := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
	for _, c := range []struct {
		i             int
		code, version string
	}{{1, librespeed.Code, librespeed.EngineVersion}, {2, fastcom.Code, fastcom.EngineVersion}, {4, cloudflare.Code, cloudflare.EngineVersion}, {5, ndt7.Code, ndt7.EngineVersion}} {
		checkMaker(t, rd.General.Engines[c.i], st, c.code, c.version)
	}
	checkBounds(t, rd.General.Engines, st)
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

// checkMaker: the maker makes its engine and names its code and version.
func checkMaker(t *testing.T, m runner.EngineMaker, st speedconf.Settings, code, version string) {
	t.Helper()
	e, err := m.Make(st)
	if err != nil || e.Code() != code || m.Code != code || m.Version != version {
		t.Fatalf("%s maker %v %v", code, e, err)
	}
}

// checkBounds: each engine's run bound comes from its own package.
func checkBounds(t *testing.T, engines []runner.EngineMaker, st speedconf.Settings) {
	t.Helper()
	if d, o := engines[1].Bounds(st); d != librespeed.RunBound(librespeed.FromSettings(st.Speedtest.LibreSpeed)) || o == 0 {
		t.Fatalf("bounds %v %d", d, o)
	}
	if d, o := engines[2].Bounds(st); d != fastcom.RunBound() || o != fastcom.Overshoot() {
		t.Fatalf("fastcom bounds %v %d", d, o)
	}
	if d, o := engines[4].Bounds(st); d != cloudflare.RunBound() || o == 0 {
		t.Fatalf("cloudflare bounds %v %d", d, o)
	}
}
