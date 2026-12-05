package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"slices"
	"strings"
	"testing"

	"nmb/internal/speedstore"
)

// Package SRVLOC: each engine's row carries engine, server IP, name, location and host into
// the speed CSV, the cells in the right columns.
func TestSRVLOC_ServerColumnsPerEngine(t *testing.T) {
	rows := []struct{ engine, ip, name, loc, host string }{
		{"ookla", "192.0.2.10", "OPC NETWORKS Kft.", "Kecskemét, Hungary", "speedtest.opcnet.hu:8080"},
		{"cloudflare", "192.0.2.11", "Cloudflare Edge (BUD)", "Budapest, HU (BUD)", "speed.cloudflare.com"},
		{"fastcom", "192.0.2.12", "Fast.com (Netflix): bud001", "Budapest, HU · 5 servers", "ipv4-c001-bud001.1.oca.nflxvideo.net"},
		{"rtr", "192.0.2.13", "RTR https 100G AT #2 (Vienna)", "", "vie2-httpv4.netztest.at:443"},
		{"librespeed", "192.0.2.14", "Prague, Czech Republic (CESNET)", "Prague, Czech Republic", "speedtest.cesnet.cz"},
		{"iperf3", "192.0.2.15", "Example ISP", "Vienna, AT", "iperf.example.net:5201"},
	}
	cols := SpeedColumns()
	at := func(name string) int { return slices.Index(cols, name) }
	for _, c := range rows {
		r := speedstore.Row{ID: 1, TS: 1, Trigger: "manual", Status: "ok", Engine: c.engine, ServerIP: ptr(c.ip),
			ServerName: ptr(c.name), ServerHost: ptr(c.host)}
		if c.loc != "" {
			r.ServerLocation = ptr(c.loc)
		}
		line := oneRow(t, cols, func(out *bytes.Buffer) error {
			return WriteSpeed(context.Background(), out, pagerOf(r), Options{})
		})
		rec, _ := csv.NewReader(strings.NewReader(line)).Read()
		got := []string{rec[at("engine")], rec[at("server_ip")], rec[at("server_name")], rec[at("server_location")], rec[at("server_host")]}
		want := []string{c.engine, c.ip, c.name, c.loc, c.host}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", c.engine, got, want)
		}
	}
}
