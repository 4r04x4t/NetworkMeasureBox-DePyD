//go:build !router

package drivers

import (
	"testing"

	"nmb/internal/maint"
	"nmb/internal/netdrivers"
	"nmb/internal/web/server"
)

type reg struct{ r []server.Route }

func (g *reg) Register(r server.Route) error { g.r = append(g.r, r); return nil }

func TestDriversRoute(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("made without sources")
	}
	known := false
	a, err := New(Deps{Ifaces: func() []netdrivers.Iface { return []netdrivers.Iface{{Name: "eth0", Driver: "r8169"}} },
		Report: func() (maint.Drivers, bool) {
			return maint.Drivers{MissingFirmware: []string{"rtl_nic/rtl8168h-2.fw"}}, known
		}})
	if err != nil {
		t.Fatal(err)
	}
	g := &reg{}
	if err := a.Register(g); err != nil || len(g.r) != 1 || g.r[0].Role != server.RoleOwner || g.r[0].Method != "GET" {
		t.Fatalf("%+v %v", g.r, err)
	}
	v := a.serveGet(nil).Body.(View)
	if v.Known || len(v.MissingFirmware) != 0 || v.Unbound == nil || len(v.Interfaces) != 1 {
		t.Fatalf("report not known: %+v", v)
	}
	known = true
	if v := a.serveGet(nil).Body.(View); !v.Known || len(v.MissingFirmware) != 1 {
		t.Fatalf("report known: %+v", v)
	}
}
