package firewall

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nmb/platform/linux/nft"
)

type fakeFwd struct {
	on     bool
	writes int
	err    error
}

func (f *fakeFwd) Set(_ string, on bool) error {
	if f.err != nil {
		return f.err
	}
	f.on = on
	f.writes++
	return nil
}

func routerText(r RouterLinks) string {
	txt := ""
	for _, tb := range RouterModel(Roles(snap()), []string{"eth0"}, r) {
		txt += nft.Text(tb)
	}
	return txt
}

// nmb_nat: IPv4 masquerade on the WAN only, LAN→WAN, DMZ only to the WAN, MSS clamp, final drop.
func TestRouterModel(t *testing.T) {
	txt := routerText(RouterLinks{LAN: "docker0", WAN: "eth0", DMZ: "wg0"})
	for _, want := range []string{`oifname "eth0" meta nfproto ipv4 masquerade`, `iifname "docker0" oifname "eth0" accept`,
		`iifname "wg0" oifname "eth0" accept`, `iifname "docker0" accept`, `iifname "wg0" meta l4proto 17 th dport 53 accept`,
		`iifname "wg0" drop`, `table inet nmb_nat`} {
		if !strings.Contains(txt, want) {
			t.Errorf("router model lacks %q", want)
		}
	}
	if strings.Contains(txt, `iifname "wg0" oifname "docker0" accept`) || strings.Contains(txt, `iifname "eth0" oifname "docker0" accept`) {
		t.Error("the DMZ or the WAN may open connections into the LAN")
	}
	if strings.Contains(txt, `iifname "docker0" meta l4proto 6 th dport 5201 drop`) {
		t.Error("the LAN is still treated as a foreign link")
	}
}

func TestRouterLinksValid(t *testing.T) {
	for _, r := range []RouterLinks{{LAN: "a", WAN: "a"}, {LAN: "a"}, {LAN: "a b", WAN: "c"}, {LAN: "a", WAN: "b", DMZ: "a"}} {
		if r.Valid() {
			t.Errorf("%+v accepted", r)
		}
	}
	if (&Controller{}).SetRouter(&RouterLinks{LAN: "a", WAN: "a"}) {
		t.Error("controller took invalid links")
	}
}

// Forwarding: on only with an owner and verified router tables; off when they go; a value set
// by someone else is never written while NMB does not want forwarding.
func TestForwardingOwners(t *testing.T) {
	b, f := &fakeBackend{}, &fakeFwd{}
	c := &Controller{Backend: b, Forward: f, Enforce: func() (bool, string) { return false, "off" }, Conns: conns("192.0.2.10:22")}
	c.Step(context.Background(), snap())
	if f.writes != 0 || c.Status().Forwarding {
		t.Fatalf("written without an owner: %+v", c.Status())
	}
	c.SetRouter(&RouterLinks{LAN: "docker0", WAN: "eth0"})
	c.Step(context.Background(), snap())
	if st := c.Status(); !f.on || !st.Forwarding || st.State != StateVerified || st.FwdOwners[0] != "router" {
		t.Fatalf("router: %+v", st)
	}
	b.diff = "lost"
	c.Step(context.Background(), snap())
	if f.on || c.Status().Forwarding {
		t.Fatal("forwarding stayed on with unverified tables")
	}
	b.diff = ""
	c.SetRouter(nil)
	c.Step(context.Background(), snap())
	if f.on || c.Status().State != StateOff || b.removed == 0 {
		t.Fatalf("after router: %+v", c.Status())
	}
	f.err = errors.New("ro")
	c.SetRouter(&RouterLinks{LAN: "docker0", WAN: "eth0"})
	c.Step(context.Background(), snap())
	if c.Status().Forwarding {
		t.Fatal("a failed write reported forwarding")
	}
}

// The access point is a second LAN segment: it reaches the box, the WAN, the DMZ and the LAN;
// the WAN and the DMZ never open connections into it.
func TestRouterModelWLAN(t *testing.T) {
	txt := routerText(RouterLinks{LAN: "docker0", WAN: "eth0", DMZ: "wg0", WLAN: "wlan9"})
	for _, want := range []string{`iifname "wlan9" accept`, `iifname "wlan9" oifname "eth0" accept`, `iifname "wlan9" oifname "wg0" accept`,
		`iifname "wlan9" oifname "docker0" accept`, `iifname "docker0" oifname "wlan9" accept`} {
		if !strings.Contains(txt, want) {
			t.Errorf("router model lacks %q", want)
		}
	}
	for _, bad := range []string{`iifname "eth0" oifname "wlan9" accept`, `iifname "wg0" oifname "wlan9" accept`} {
		if strings.Contains(txt, bad) {
			t.Errorf("router model has %q", bad)
		}
	}
	for _, r := range []RouterLinks{{LAN: "a", WAN: "b", WLAN: "a"}, {LAN: "a", WAN: "b", WLAN: "b"}, {LAN: "a", WAN: "b", DMZ: "c", WLAN: "c"}, {LAN: "a", WAN: "b", WLAN: "x y"}} {
		if r.Valid() {
			t.Errorf("%+v accepted", r)
		}
	}
}
