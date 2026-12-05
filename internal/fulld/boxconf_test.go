//go:build !router

package fulld

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"

	"nmb/internal/config/schema"
	"nmb/internal/web/api/config"
)

// SETWEB: the box settings file takes only box keys with values the page's check passes (a
// hand-edited line cannot hand nmbd a bad value), and a written file reads back the same.
func TestBoxConfRoundTrip(t *testing.T) {
	got := parseBoxConf([]byte("isp.contract_down_mbps = 250\nisp.account_id = 4711-A\ntelegram.token = 1:x\n" +
		"data_cap.period = week\nspeedtest.automated_engine = ookla\nspeedtest.server_id = 0\ngarbage\n"))
	want := map[string]string{"isp.contract_down_mbps": "250.0", "isp.account_id": "4711-A", "speedtest.automated_engine": "ookla",
		"speedtest.server_id": "auto"} // 0 is the key's word for the program's choice
	if !maps.Equal(got, want) {
		t.Fatalf("parsed %v", got)
	}
	p := boxPlaces(t)
	b := boxConf{p}
	vals := map[string]string{"isp.name": "Example Net", "speedtest.server_id": "1234", "speedtest.schedule_mode": "manual"}
	if err := b.Write(vals); err != nil {
		t.Fatal(err)
	}
	if m, err := b.Read(); err != nil || !maps.Equal(m, vals) {
		t.Fatalf("read back %v %v", m, err)
	}
	if id := storedServerID(StateOpener{Open: p.openState, Rule: p.fileRule()}); id != 1234 {
		t.Fatalf("server id %d", id)
	}
	if err := b.Write(map[string]string{"isp.name": "a\nb = c"}); err == nil {
		t.Fatal("a value with a line break was written")
	}
	if err := b.Write(nil); err != nil {
		t.Fatal(err)
	}
	if id := storedServerID(StateOpener{Open: p.openState, Rule: p.fileRule()}); id != 0 {
		t.Fatalf("server id %d after removal", id)
	}
}

// SETWEB slices 2-3: what the page stores is what nmbd uses: the merged settings read (engine
// choice, schedule mode, connection type) and the report's contract.
func TestBoxSettingsReachTheDaemon(t *testing.T) {
	p := boxPlaces(t)
	if err := (boxConf{p}).Write(map[string]string{"speedtest.automated_engine": "cloudflare", "speedtest.mixed_engines": "rtr,iperf3",
		"speedtest.schedule_mode": "manual", "data_cap.period": "day", "data_cap.reset_day": "5", "isp.connection_type": "fiber",
		"isp.name": "Example Net", "isp.contract_down_mbps": "500.0", "isp.guaranteed_up_mbps": "20.5"}); err != nil {
		t.Fatal(err)
	}
	conf := p.webSettings().Read()
	if conf.Speedtest.AutomatedEngine != schema.SpeedtestAutomatedEngineCloudflare || len(conf.Speedtest.MixedEngines) != 2 ||
		conf.Speedtest.ScheduleMode != schema.SpeedtestScheduleModeManual || conf.DataCap.Period != schema.DataCapPeriod("day") ||
		conf.DataCap.ResetDay != 5 || conf.ISP.ConnectionType != "fiber" {
		t.Fatalf("settings %+v %+v %+v", conf.Speedtest, conf.DataCap, conf.ISP)
	}
	f := readISP(ispConf{src: p.speedconfSource(), box: boxConf{p}})
	if f.provider != "Example Net" || f.contract.OfferedDown != 500_000_000 || f.contract.GuaranteedUp != 20_500_000 {
		t.Fatalf("isp %+v", f)
	}
	if len(config.BoxKeys()) == 0 {
		t.Fatal("no box keys")
	}
}

// boxPlaces are bedPlaces with the daemon's folder and root's nmb.conf letting the page set
// values ([web] actions = all), as on a box where the page may save.
func boxPlaces(t *testing.T) Places {
	t.Helper()
	p := bedPlaces(t)
	if err := os.Mkdir(filepath.Join(p.StateRoot, folderName), stateMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(p.StateRoot, folderName), stateMode); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	p.ConfFolder = t.TempDir()
	if err := os.Chmod(p.ConfFolder, 0o755); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	conf := filepath.Join(p.ConfFolder, speedconf.FileName)
	if err := os.WriteFile(conf, []byte("[web]\nenabled = true\nactions = all\n"), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := os.Chmod(conf, 0o644); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	return p
}

// SETWEB slice 5: the [storage] keys reach the database's prune as OwnerRetention.
func TestBoxRetention(t *testing.T) {
	p := boxPlaces(t)
	if o := (boxConf{p}).retention(); o.KeepDays != 0 || o.MinFreeBytes != 0 || o.NoCleanup {
		t.Fatalf("unset: %+v", o)
	}
	if err := (boxConf{p}).Write(map[string]string{"storage.keep_days": "30", "storage.min_free_mb": "2", "storage.auto_cleanup": "false"}); err != nil {
		t.Fatal(err)
	}
	if o := (boxConf{p}).retention(); o.KeepDays != 30 || o.MinFreeBytes != 2<<20 || !o.NoCleanup {
		t.Fatalf("set: %+v", o)
	}
}
