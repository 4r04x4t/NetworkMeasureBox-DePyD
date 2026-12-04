//go:build !router

package fulld

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nmb/internal/netx"
	"nmb/internal/speedstore"
)

// MISC-C4: the default routes of both families from the tables, in a fixed order.
func TestDiagRoutes(t *testing.T) {
	dir := t.TempDir()
	r4 := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\neth9\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	if err := os.WriteFile(filepath.Join(dir, "route"), []byte(r4), 0o600); err != nil {
		t.Fatal(err)
	}
	got := diagRoutes(netx.Sources{Route: filepath.Join(dir, "route"), Route6: filepath.Join(dir, "none")})(context.Background())
	if !slices.Equal(got, []string{"IPv4 default: link eth9, metric 100", "IPv6 default: none"}) {
		t.Fatalf("%q", got)
	}
}

// MISC-C4: a result row is its time, engine, trigger, status and only the figures it has; the
// client address is never written.
func TestDiagRowText(t *testing.T) {
	down, ping, ip := int64(94_300_000), int64(12_500), "203.0.113.9"
	got := rowText(speedstore.Row{TS: 1_764_838_800_000, Engine: "iperf3", Trigger: "scheduled", Status: "ok", DownBps: &down, PingUs: &ping, ClientIP: &ip})
	if got != "2025-12-04T09:00:00Z iperf3 scheduled ok, down 94.3 Mbit/s, ping 12.5 ms" {
		t.Fatalf("%q", got)
	}
	if diagRows(nil)(context.Background()) != nil {
		t.Fatal("rows without a store")
	}
}
