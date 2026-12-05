//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
)

func writeRootConf(t *testing.T, p Places, text string) {
	t.Helper()
	conf := filepath.Join(p.ConfFolder, speedconf.FileName)
	if err := os.WriteFile(conf, []byte("[web]\nenabled = true\nactions = all\n"+text), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}

// AUTO: the defaults (no cron: the intervals; the gate on at 2 % of the contract, 500 kb/s
// without one), root's file with the idle_threshold aliases, the canonical key over its alias,
// and the box file over root's file.
func TestAutoConf(t *testing.T) {
	p := boxPlaces(t)
	a := autoConf{src: p.speedconfSource(), box: boxConf{p}, keys: schema.Load()}
	if got := a.read(); got.Cron != "" || got.Gate != (runner.Gate{Mode: "percent", Percent: 2, Kbps: 500}) {
		t.Fatalf("defaults %+v", got)
	}
	writeRootConf(t, p, "[speedtest]\nschedule_cron = 0 */2 * * *\nidle_threshold_mode = fixed\nidle_threshold_kbps = 800\n"+
		"idle_threshold_percent = 7\n[traffic_gate]\nthreshold_percent = 3\n[isp]\ncontract_down_mbps = 250\n")
	got := a.read()
	want := runner.Auto{Cron: "0 */2 * * *", Gate: runner.Gate{Mode: "fixed", Percent: 3, Kbps: 800, ContractDownMbps: 250}}
	if got != want {
		t.Fatalf("root's file: %+v", got)
	}
	if err := (boxConf{p}).Write(map[string]string{"speedtest.schedule_cron": "*/30 * * * *", "traffic_gate.mode": "percent"}); err != nil {
		t.Fatal(err)
	}
	if got = a.read(); got.Cron != "*/30 * * * *" || got.Gate.Mode != "percent" {
		t.Fatalf("box file: %+v", got)
	}
	writeRootConf(t, p, "[speedtest]\nidle_threshold_kbps = lots\n")
	if err := (boxConf{p}).Write(nil); err != nil {
		t.Fatal(err)
	}
	if got = a.read(); got.Gate.Kbps != 500 {
		t.Fatalf("a refused value: %+v", got)
	}
}
