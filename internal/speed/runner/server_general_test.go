//go:build !router

package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/iperfpub"
	"nmb/internal/speedstore"
)

// srvlocCase is one engine's recorded record and the columns it must give (package SRVLOC).
type srvlocCase struct {
	file, name, location, host, colo string
	id                               int64
}

func srvlocCases() []srvlocCase {
	return []srvlocCase{
		{file: "ookla", name: "OPC NETWORKS Kft.", location: "Kecskemét, Hungary", host: "speedtest.opcnet.hu:8080", id: 2276},
		{file: "cloudflare", name: "Cloudflare Edge (BUD)", location: "Budapest, HU (BUD)", host: "speed.cloudflare.com", colo: "BUD"},
		{file: "fastcom", name: "Fast.com (Netflix): ipv4-c001-bud001-digi-isp", location: "Budapest, HU · 5 servers",
			host: "ipv4-c001-bud001-digi-isp.1.oca.nflxvideo.net", colo: "BUD"},
		{file: "rtr", name: "RTR https 100G AT #2 (Vienna)", host: "vie2-httpv4.netztest.at:443"},
		{file: "librespeed", name: "Prague, Czech Republic (CESNET)", location: "Prague, Czech Republic", host: "speedtest.cesnet.cz", id: 79},
	}
}

func srvlocRecord(t *testing.T, file string) serverRecord {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "srvloc", file+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec httpRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec.serverRecord
}

func text(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestServerColumnsPerEngine(t *testing.T) {
	for _, c := range srvlocCases() {
		t.Run(c.file, func(t *testing.T) {
			row := speedstore.Row{Engine: c.file, Trigger: "manual", Status: "ok"}
			serverColumns(&row, srvlocRecord(t, c.file))
			if text(row.ServerName) != c.name || text(row.ServerLocation) != c.location || text(row.ServerHost) != c.host || text(row.Colo) != c.colo {
				t.Fatalf("got %q %q %q %q", text(row.ServerName), text(row.ServerLocation), text(row.ServerHost), text(row.Colo))
			}
			if (c.id == 0) != (row.ServerID == nil) || (row.ServerID != nil && *row.ServerID != c.id) {
				t.Fatalf("server_id %v, want %d", row.ServerID, c.id)
			}
			if err := row.Prepare(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestServerColumnsKeepPlanHost(t *testing.T) {
	row := speedstore.Row{ServerHost: ptr("planned:5201")}
	serverColumns(&row, srvlocRecord(t, "librespeed"))
	if *row.ServerHost != "planned:5201" {
		t.Fatal(*row.ServerHost)
	}
}

func TestServerColumnsHostile(t *testing.T) {
	row := speedstore.Row{Engine: "librespeed", Trigger: "manual", Status: "ok"}
	serverColumns(&row, srvlocRecord(t, "hostile"))
	name := text(row.ServerName)
	if strings.ContainsAny(name, "\a\u202e") || utf8.RuneCountInString(name) != serverTextMax {
		t.Fatalf("name not cleaned: %q", name)
	}
	if text(row.ServerLocation) != "[31m" || row.Colo != nil {
		t.Fatalf("location %q colo %q", text(row.ServerLocation), text(row.Colo))
	}
	if err := row.Prepare(); err != nil {
		t.Fatal(err)
	}
	if untrusted("\xff") != nil {
		t.Fatal("invalid UTF-8 kept")
	}
}

func TestIperfColumns(t *testing.T) {
	list := []iperfpub.Server{{Host: "iperf.example.net", Port: 5201, Country: "AT", Site: "Vienna", Provider: "Example\x1b ISP"}}
	row := speedstore.Row{ServerHost: ptr("iperf.example.net:5201")}
	iperfColumns(&row, list)
	if text(row.ServerName) != "Example ISP" || text(row.ServerLocation) != "Vienna, AT" {
		t.Fatalf("got %q %q", text(row.ServerName), text(row.ServerLocation))
	}
	other := speedstore.Row{ServerHost: ptr("192.0.2.1:5201")}
	iperfColumns(&other, list)
	if other.ServerName != nil || other.ServerLocation != nil {
		t.Fatal("unlisted server named")
	}
	if len(iperfList()) == 0 {
		t.Fatal("bundled list empty")
	}
}
