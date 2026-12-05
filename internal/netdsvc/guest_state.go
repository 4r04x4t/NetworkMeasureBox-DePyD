//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netd/wifi"
	"nmb/platform/linux/nl80211"
)

// The guest receiver's state, settings and client side (guest.go has the receiver itself).

// GuestState is the receiver's own state: the page's switch (nil: [guest_wifi] enabled decides)
// and the saved network last joined, by name.
type GuestState struct {
	On   *bool  `json:"on,omitempty"`
	SSID string `json:"ssid,omitempty"`
}

func (g *guestCtl) loadState() GuestState {
	var st GuestState
	if b, err := readBounded(g.stateFile, guestStateMax); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// remember keeps a joined saved network as the one to rejoin after a restart.
func (g *guestCtl) remember(ssid string, err error) {
	if err != nil || g.stateFile == "" {
		return
	}
	if _, ok := g.saved.find(ssid); !ok {
		ssid = "" // an unsaved join is for this run only
	}
	st := g.loadState()
	st.SSID = ssid
	_ = writeJSON(g.stateFile, st)
	g.set = false // the next sync takes the remembered network into the plan
}

// switchLocked keeps the page's switch; call applies it right after.
func (g *guestCtl) switchLocked(on bool) string {
	st := g.loadState()
	st.On = &on
	if writeJSON(g.stateFile, st) != nil {
		return ErrCodeSaveFailed
	}
	g.set = false
	return ""
}

// effective is the plan with the page's switch and remembered network over the settings.
func (g *guestCtl) effective() (wifi.GuestPlan, error) {
	st := g.loadState()
	p, err := g.plan(st.On)
	if err != nil || p.Iface() == "" || st.SSID == "" {
		return p, err
	}
	if n, ok := g.saved.find(st.SSID); ok {
		p = p.WithNetwork(n)
	}
	return p, nil
}

// CallGuest sends one guest verb and reads netd's answer.
func CallGuest(ctx context.Context, dial Dial, clk clock.Clock, r WifiRequest) (GuestReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return GuestReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(guestProbeMax + wifiOpBound + ioBound))
	b, _ := json.Marshal(r) // #nosec G117 -- the passphrase goes to netd's root-only socket, the purpose of the call
	if _, err := c.Write(append(b, '\n')); err != nil {
		return GuestReply{}, err
	}
	var a struct {
		GuestReply
		Refused string `json:"refused"`
	}
	if err := json.NewDecoder(c).Decode(&a); err != nil {
		return GuestReply{}, err
	}
	if a.Refused != "" {
		return GuestReply{}, ErrRefused
	}
	return a.GuestReply, nil
}

// guestPlan reads [guest_wifi], the regulatory domain and the [wifi] manage interface.
// on, when set, is the page's switch over [guest_wifi] enabled.
func (n *netCtl) guestPlan(on *bool) (wifi.GuestPlan, error) {
	gs, c1 := speedconf.SectionValues(n.root, "guest_wifi", wifi.KeysGuest)
	if on != nil {
		gs["enabled"] = fmt.Sprint(*on)
	}
	ws, c2 := speedconf.SectionValues(n.root, "wifi", wifi.KeysWifi)
	for _, c := range []string{c1, c2} {
		if c != "" {
			return wifi.GuestPlan{}, fmt.Errorf("settings: %s", c)
		}
	}
	nv, _, err := netValues(n.root, n.store, []string{"wifi_country_code"})
	if err != nil {
		return wifi.GuestPlan{}, err
	}
	return wifi.LoadGuest(gs, nv, ws["manage"], os.DirFS("/"))
}

// scanOf is the kernel's scan list of iface.
func scanOf(ctx context.Context, iface string) []nl80211.BSS {
	for _, x := range ReadWifi(ctx).Ifaces {
		if x.Name == iface {
			return x.Scan
		}
	}
	return nil
}
