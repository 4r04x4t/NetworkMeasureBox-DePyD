//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"nmb/internal/probe/result"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/reserved"
)

func TestProbeSettingsFromConf(t *testing.T) {
	dir := t.TempDir()
	t1, t2 := reserved.IPv4(reserved.BlockBoxWAN, 1), reserved.IPv4(reserved.BlockISP, 2)
	conf := "[probe]\n" +
		"targets = " + t1.String() + ", " + t2.String() + ", " + t1.String() + "\n" +
		"ping_interval_ms = 250\n" +
		"outage_loss_seconds = 30\n" +
		"socket_buffer_kb = 128\n" +
		"batch_flush_sec = 5\n"
	if err := os.WriteFile(filepath.Join(dir, "nmb.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	p := madeUp()
	p.ConfFolder = dir
	p.RootUID = uint32(os.Getuid()) // #nosec G115 -- test uid fits uint32
	ps := p.probeSettings()
	if len(ps.targets) != 2 || ps.targets[0] != t1 || ps.targets[1] != t2 {
		t.Fatalf("targets = %v, want [%s %s]", ps.targets, t1, t2)
	}
	if ps.interval != 250*time.Millisecond || ps.outageThreshold != 30*time.Second ||
		ps.rcvBuf != 128<<10 || ps.flush != 5*time.Second {
		t.Fatalf("unexpected probeSettings: %+v", ps)
	}
	cfg := p.Probe()
	if cfg == nil || len(cfg.Targets) != 2 || cfg.Interval != 250*time.Millisecond ||
		cfg.Outage.Threshold != 30*time.Second || cfg.Open == nil {
		t.Fatalf("unexpected ProbeConfig: %+v", cfg)
	}
}

func TestProbeSettingsFallbackOnBadValues(t *testing.T) {
	dir := t.TempDir()
	t1 := reserved.IPv4(reserved.BlockBoxWAN, 1)
	conf := "[probe]\n" +
		"targets = 127.0.0.1," + t1.String() + "\n" +
		"ping_interval_ms = 5\n" +
		"outage_loss_seconds = 0\n" +
		"socket_buffer_kb = 4\n" +
		"batch_flush_sec = 999\n"
	if err := os.WriteFile(filepath.Join(dir, "nmb.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	p := madeUp()
	p.ConfFolder = dir
	p.RootUID = uint32(os.Getuid()) // #nosec G115 -- test uid fits uint32
	ps := p.probeSettings()
	wantTargets := Targets()
	if len(ps.targets) != len(wantTargets) || ps.targets[0] != wantTargets[0] {
		t.Fatalf("bad targets did not fall back: %v", ps.targets)
	}
	if ps.interval != probeInterval || ps.outageThreshold != 0 || ps.rcvBuf != probeRcvBuf || ps.flush != historyFlush {
		t.Fatalf("bad values did not fall back to defaults: %+v", ps)
	}
}

func TestProbeHistoryUsesCustomTargets(t *testing.T) {
	root := t.TempDir()
	t1, t2 := reserved.IPv4(reserved.BlockBoxWAN, 10), reserved.IPv4(reserved.BlockISP, 20)
	p := testPlacesWithConf(t, root, "[probe]\ntargets = "+t1.String()+", "+t2.String()+"\nbatch_flush_sec = 3\n")
	cfg := p.Probe()
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	sink, err := cfg.History(clk)
	if err != nil {
		t.Fatal(err)
	}
	h := sink.(*History)
	defer h.Close(time.Minute)
	if h.flushEvery != 3*time.Second || len(h.ids) != 2 || h.byAddr[t1] == 0 || h.byAddr[t2] == 0 {
		t.Fatalf("unexpected history config flush=%v ids=%v byAddr=%v", h.flushEvery, h.ids, h.byAddr)
	}
	h.RTT(1, t0.UnixMilli(), 2200*time.Microsecond)
	h.Sample(result.Result{Target: 1, Outcome: result.Answered, TxWallMs: t0.UnixMilli()})
	clk.Advance(3 * time.Second)
	waitSampleCount(t, h.db, t0, 1)
}

func testPlacesWithConf(t *testing.T, root, conf string) Places {
	t.Helper()
	for _, sub := range []string{filepath.Join("run", folderName), filepath.Join("run", historyFolder), filepath.Join("state", folderName), filepath.Join("state", historyFolder), "conf"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "conf", "nmb.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	return Places{
		RunRoot:    filepath.Join(root, "run"),
		StateRoot:  filepath.Join(root, "state"),
		ConfFolder: filepath.Join(root, "conf"),
		RootUID:    uint32(os.Getuid()), // #nosec G115 -- test uid fits uint32
		UID:        uint32(os.Getuid()), // #nosec G115 -- test uid fits uint32
		GID:        uint32(os.Getgid()), // #nosec G115 -- test gid fits uint32
		Known:      true,
	}
}

func waitSampleCount(t *testing.T, db *sqlite.Store, from time.Time, want int) {
	t.Helper()
	for range 2000 {
		p, err := db.Samples(t.Context(), store.None[int64](), from, from.Add(time.Minute), "", 10)
		if err == nil && len(p.Rows) >= want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("timed out waiting for %d flushed samples", want)
}
