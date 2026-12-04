package fulld

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"

	"nmb/internal/web/api/config"
)

// SETWEB: the box settings file takes only box keys with values the page's check passes (a
// hand-edited line cannot hand nmbd a bad value), and a written file reads back the same.
func TestBoxConfRoundTrip(t *testing.T) {
	got := parseBoxConf([]byte("isp.contract_down_mbps = 250\nisp.account_id = 4711-A\ntelegram.token = 1:x\n" +
		"isp.connection_type = pigeon\nisp.connection_type = fiber\ngarbage\n"))
	want := map[string]string{"isp.contract_down_mbps": "250.0", "isp.account_id": "4711-A", "isp.connection_type": "fiber"}
	if !maps.Equal(got, want) {
		t.Fatalf("parsed %v", got)
	}
	p := boxPlaces(t)
	b := boxConf{p}
	vals := map[string]string{"isp.name": "Example Net", "isp.circuit_id": "C-1", "isp.contract_up_mbps": "40.0"}
	if err := b.Write(vals); err != nil {
		t.Fatal(err)
	}
	if m, err := b.Read(); err != nil || !maps.Equal(m, vals) {
		t.Fatalf("read back %v %v", m, err)
	}
	if err := b.Write(map[string]string{"isp.name": "a\nb = c"}); err == nil {
		t.Fatal("a value with a line break was written")
	}
	if err := b.Write(nil); err != nil {
		t.Fatal(err)
	}
	if m, err := b.Read(); err != nil || len(m) != 0 {
		t.Fatalf("after removal %v %v", m, err)
	}
}

// SETWEB slice 2: what the page stores is what nmbd uses: the connection type in the merged
// settings read and the report's contract.
func TestBoxSettingsReachTheDaemon(t *testing.T) {
	p := boxPlaces(t)
	if err := (boxConf{p}).Write(map[string]string{"isp.connection_type": "fiber",
		"isp.name": "Example Net", "isp.contract_down_mbps": "500.0", "isp.guaranteed_up_mbps": "20.5"}); err != nil {
		t.Fatal(err)
	}
	conf := p.webSettings().Read()
	if conf.ISP.ConnectionType != "fiber" {
		t.Fatalf("settings %+v", conf.ISP)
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
	if err := os.Chmod(filepath.Join(p.StateRoot, folderName), stateMode); err != nil {
		t.Fatal(err)
	}
	p.ConfFolder = t.TempDir()
	if err := os.Chmod(p.ConfFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(p.ConfFolder, speedconf.FileName)
	if err := os.WriteFile(conf, []byte("[web]\nenabled = true\nactions = all\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conf, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
