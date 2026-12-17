//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"time"

	"nmb/internal/adblock/ctlproto"
	"nmb/internal/botstat"
	"nmb/internal/clock"
	"nmb/internal/dyndns"
	"nmb/internal/ipc"
	"nmb/internal/maint"
	"nmb/internal/netdrivers"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/web/api/boxinfo"
)

// The bot's status verbs (package BOTP, slice 2; internal/botstat): each is a small fixed
// summary of what the web page's areas already read from netd, nmb-wg, nmb-ovpn, nmb-adblock,
// the DynDNS updater and the maintenance helper's status file. Root may call them; routerd
// opens them to the bot (botverbs_general.go). They read only: nothing is changed.

// botStatusBound bounds one verb's reads of the other services.
const botStatusBound = 5 * time.Second

// dyndnsLive holds the running DynDNS updater (set by dyndnsArea), for its last result.
type dyndnsLive struct {
	u atomic.Pointer[dyndns.Updater]
}

// botStatusReads are the reads behind the verbs; a seam for the tests.
type botStatusReads struct {
	wifi    func(ctx context.Context) (netdsvc.WifiStatus, error)
	wg      func(ctx context.Context) (json.RawMessage, error)
	ovpn    func(ctx context.Context) (json.RawMessage, error)
	adblock func(ctx context.Context) (json.RawMessage, error)
	dyndns  func() (dyndns.Settings, *dyndns.Status)
	maint   func() (maint.Status, error)
	ifaces  func() []netdrivers.Iface // package GAPS-4
	health  func() botstat.Health
	clk     clock.Clock
}

// realBotStatusReads are the box's reads.
func (p Places) realBotStatusReads(clk clock.Clock) botStatusReads {
	status := func(sock string) func(ctx context.Context) (json.RawMessage, error) {
		return func(ctx context.Context) (json.RawMessage, error) {
			return ctlStatus(ctx, sock, clk.Wall().Add(botStatusBound))
		}
	}
	return botStatusReads{
		clk:  clk,
		wifi: func(ctx context.Context) (netdsvc.WifiStatus, error) { return netdsvc.CallWifi(ctx, netdDial, clk) },
		wg:   status(wgSocket), ovpn: status(ovpnSocket),
		adblock: func(ctx context.Context) (json.RawMessage, error) {
			rep, err := adblockCall(ctx, clk, ctlproto.Request{Verb: "status"})
			if err == nil && !rep.OK {
				err = errors.New("adblock: status refused")
			}
			return rep.Status, err
		},
		dyndns: func() (dyndns.Settings, *dyndns.Status) {
			s, _ := dyndnsStore{p}.Load()
			if p.dyn == nil {
				return s, nil
			}
			if u := p.dyn.u.Load(); u != nil {
				st := u.Status()
				return s, &st
			}
			return s, nil
		},
		maint:  func() (maint.Status, error) { return maint.ReadStatus(maint.StatusFile()) },
		ifaces: sysIfaces,
		health: p.readBotHealth,
	}
}

// verbs are the six read-only bot status verbs over r.
func (r botStatusReads) verbs() []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	v := func(name string, f func(ctx context.Context) any) ipc.Verb {
		return ipc.Verb{Spec: ipc.Spec{Name: name, Callers: callers}, Handle: func(ctx context.Context, _ *ipc.Request) (any, error) {
			ctx, cancel := r.clk.WithTimeout(ctx, botStatusBound)
			defer cancel()
			return f(ctx), nil
		}}
	}
	return []ipc.Verb{
		v(botstat.VerbWifi, func(ctx context.Context) any { return r.wifiSummary(ctx) }),
		v(botstat.VerbVPN, func(ctx context.Context) any { return r.vpnSummary(ctx) }),
		v(botstat.VerbAdblock, func(ctx context.Context) any { return r.adblockSummary(ctx) }),
		v(botstat.VerbDyndns, func(context.Context) any { return r.dyndnsSummary() }),
		v(botstat.VerbDrivers, func(context.Context) any { return r.driversSummary() }),
		v(botstat.VerbHealth, func(context.Context) any { return r.healthSummary() }),
	}
}

// word is s when it is a code's word, else other (a service's word never reaches the bot raw).
func word(s, other string) string {
	if (botstat.Adblock{State: s}).Check() {
		return s
	}
	return other
}

func (r botStatusReads) wifiSummary(ctx context.Context) botstat.Wifi {
	st, err := r.wifi(ctx)
	if err != nil {
		return botstat.Wifi{State: botstat.Unavailable}
	}
	w := botstat.Wifi{State: word(st.State, netdsvc.WifiFailed), Radios: len(st.Ifaces)}
	if s := st.Station; s != nil {
		w.Station, w.FreqMHz = word(s.State, "unknown"), max(0, min(s.FreqMHz, 100000))
	}
	return w
}

func (r botStatusReads) vpnSummary(ctx context.Context) botstat.VPN {
	var out botstat.VPN
	var wg struct {
		Enabled bool              `json:"enabled"`
		Port    int64             `json:"port"`
		Peers   []json.RawMessage `json:"peers"`
	}
	if raw, err := r.wg(ctx); err == nil && json.Unmarshal(raw, &wg) == nil {
		out.WireGuard = botstat.Server{State: onOff(wg.Enabled), Port: max(0, min(wg.Port, 65535)), Peers: min(len(wg.Peers), 10000)}
	} else {
		out.WireGuard.State = botstat.Unavailable
	}
	var ov struct {
		State    string `json:"state"`
		Settings struct {
			Port int64 `json:"port"`
		} `json:"settings"`
		Clients []json.RawMessage `json:"clients"`
	}
	if raw, err := r.ovpn(ctx); err == nil && json.Unmarshal(raw, &ov) == nil {
		out.OpenVPN = botstat.Server{State: word(ov.State, "unknown"), Port: max(0, min(ov.Settings.Port, 65535)), Peers: min(len(ov.Clients), 10000)}
	} else {
		out.OpenVPN.State = botstat.Unavailable
	}
	return out
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (r botStatusReads) adblockSummary(ctx context.Context) botstat.Adblock {
	var st adblockStatus
	raw, err := r.adblock(ctx)
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return botstat.Adblock{State: botstat.Unavailable}
	}
	a := botstat.Adblock{State: word(st.State, "unknown")}
	for _, l := range st.Lists {
		if l.Enabled {
			a.Lists++
		}
	}
	a.Lists = min(a.Lists, 10000)
	return a
}

func (r botStatusReads) dyndnsSummary() botstat.Dyndns {
	s, st := r.dyndns()
	d := botstat.Dyndns{Enabled: s.Enabled}
	if s.Provider != "" {
		d.Provider = word(s.Provider, "other")
	}
	if st != nil && st.Result != "" {
		d.Result, d.LastTS = word(st.Result, "unknown"), max(0, min(st.LastTS, 1<<40))
	}
	return d
}

// driverIfaces are the interfaces for the bot (package GAPS-4), at most botstat.MaxIfaces.
func (r botStatusReads) driverIfaces() []botstat.DriverIface {
	if r.ifaces == nil {
		return nil
	}
	var out []botstat.DriverIface
	for _, i := range r.ifaces() {
		if len(out) == botstat.MaxIfaces {
			break
		}
		d := botstat.DriverIface{Name: i.Name, Bus: i.Bus, Driver: i.Driver}
		if i.Vendor != "" {
			d.IDs = i.Vendor + ":" + i.Device
		}
		out = append(out, d)
	}
	return out
}

func (r botStatusReads) driversSummary() botstat.Drivers {
	st, err := r.maint()
	if err != nil {
		return botstat.Drivers{}
	}
	return botstat.Drivers{Known: true, MissingFirmware: min(len(st.Drivers.MissingFirmware), 10000), Unbound: min(len(st.Drivers.Unbound), 10000),
		Ifaces: r.driverIfaces()}
}

func (p Places) readBotHealth() botstat.Health {
	var h botstat.Health
	if t := boxinfo.System().CPUTemp(); t != nil {
		h.CPUTempKnown, h.CPUTempC = true, *t
	}
	disk := boxinfo.DiskOf(filepath.Join(p.StateRoot, folderName))
	if disk == nil && p.StateRoot != "" {
		disk = boxinfo.DiskOf(p.StateRoot)
	}
	if disk != nil && disk.TotalBytes > 0 {
		h.DiskKnown = true
		h.DiskTotalMB = disk.TotalBytes / (1024 * 1024)
		h.DiskFreeMB = disk.FreeBytes / (1024 * 1024)
		h.DiskFreePct = min(max(float64(disk.FreeBytes)*100/float64(disk.TotalBytes), 0), 100)
	}
	if s := storageSettings(boxConf{p}.stored()); s.MinFreeMB != nil && *s.MinFreeMB >= 0 {
		h.MinFreeMB = *s.MinFreeMB
	}
	return h
}

func (r botStatusReads) healthSummary() botstat.Health {
	if r.health == nil {
		return botstat.Health{}
	}
	h := r.health()
	if !h.Check() {
		return botstat.Health{}
	}
	return h
}
