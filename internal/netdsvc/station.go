//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netd/wifi"
)

// The Wi-Fi station verbs (brief N-07): {"op":"wifi.scan"}, {"op":"wifi.connect"} and
// {"op":"wifi.disconnect"}, from root and nmbd. Connect takes the network from root's settings
// file (never from the request), so no passphrase crosses the socket.
const (
	OpWifiScan       = "wifi.scan"
	OpWifiConnect    = "wifi.connect"
	OpWifiDisconnect = "wifi.disconnect"
	wifiOpBound      = 10 * time.Second
	stationEvery     = 30 * time.Second
	// StationDir is the station's runtime folder (wpa_supplicant's file and control socket).
	StationDir = "/run/nmb-netd/wifi"
)

// WifiRequest is one station verb.
type WifiRequest struct {
	Op     string `json:"op"`
	SSID   string `json:"ssid,omitempty"`   // wifi.join and the saved verbs
	Pass   string `json:"pass,omitempty"`   // wifi.join only; never answered or logged
	Hidden bool   `json:"hidden,omitempty"` // wifi.join
	Open   bool   `json:"open,omitempty"`   // wifi.join: the owner ticked "open network"
	Save   bool   `json:"save,omitempty"`   // wifi.join: keep it in the saved networks
}

// WifiReply is the station's answer: its state after the verb, or a refusal code.
type WifiReply struct {
	Station   wifi.Status `json:"station"`
	Error     string      `json:"error,omitempty"` // not_running, failed, ErrCode*
	Saved     []SavedNet  `json:"saved,omitempty"` // wifi.saved
	ConfirmBy int64       `json:"confirm_by_ts,omitempty"`
}

// stationCtl keeps the station on the settings: it reads the plan at start, every 30 s and
// before a connect, and applies it when it changed.
type stationCtl struct {
	st     *wifi.Station
	plan   func() (wifi.Plan, error)
	router func() bool // router mode runs: the access point may serve (nil: never)
	saved  *savedStore
	clk    clock.Clock
	logf   func(string)
	mu     sync.Mutex
	// pending is a join waiting for its confirm (wificlient.go).
	pending *joinPending
	// pendFile keeps pending across a restart (wifipending.go); "": not kept.
	pendFile string
	sum      [32]byte
	onAP     bool
	set      bool
}

// routerEvery is how often the station looks whether router mode started or ended.
const routerEvery = 2 * time.Second

func (c *stationCtl) routerOn() bool { return c.router != nil && c.router() }

func (c *stationCtl) sync(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, err := c.plan()
	on := c.routerOn()
	if !on {
		p.AP = nil // the access point serves in router mode only
	}
	if err == nil && c.set && p.Sum == c.sum && on == c.onAP {
		return
	}
	c.st.Apply(ctx, p, err)
	c.pending = nil // the settings' network replaces a join that waited
	if err == nil {
		c.sum, c.onAP, c.set = p.Sum, on, true
	}
}

func (c *stationCtl) run(ctx context.Context, clk clock.Clock) {
	c.sync(ctx)
	t := clk.NewTicker(stationEvery)
	defer t.Stop()
	r := clk.NewTicker(routerEvery)
	defer r.Stop()
	for {
		select {
		case <-ctx.Done():
			c.st.Stop()
			return
		case <-t.C():
			c.sync(ctx)
		case <-r.C():
			c.revertDue(ctx)
			c.mu.Lock()
			changed := c.routerOn() != c.onAP
			c.mu.Unlock()
			if changed {
				c.sync(ctx)
			}
		}
	}
}

// call runs one verb.
func (c *stationCtl) call(ctx context.Context, r WifiRequest) WifiReply {
	if isClientOp(r.Op) {
		var rep WifiReply
		rep.Error = c.client(ctx, r, &rep)
		rep.Station = c.st.Refresh(ctx)
		if rep.ConfirmBy == 0 {
			rep.ConfirmBy = c.pendingBy()
		}
		return rep
	}
	var err error
	switch r.Op {
	case OpWifiScan:
		err = c.st.Scan(ctx)
	case OpWifiConnect:
		c.sync(ctx)
		err = c.st.Connect(ctx)
	case OpWifiDisconnect:
		err = c.st.Disconnect(ctx)
	}
	rep := WifiReply{Station: c.st.Refresh(ctx), ConfirmBy: c.pendingBy()}
	switch {
	case errors.Is(err, wifi.ErrNotRunning):
		rep.Error = "not_running"
	case err != nil:
		rep.Error = "failed"
	}
	return rep
}

// wifiOpVerb answers a station verb.
func (s *Server) wifiOpVerb(line []byte) []byte {
	var r WifiRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Station == nil || d.Decode(&r) != nil || d.More() || !(isClientOp(r.Op) || r.Op == OpWifiScan || r.Op == OpWifiConnect || r.Op == OpWifiDisconnect) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), wifiOpBound)
	defer cancel()
	b, _ := json.Marshal(s.Station(ctx, r)) // plain types
	return b
}

// CallWifiOp sends one station verb and reads netd's answer.
func CallWifiOp(ctx context.Context, dial Dial, clk clock.Clock, op string) (WifiReply, error) {
	return CallWifiReq(ctx, dial, clk, WifiRequest{Op: op})
}

// CallWifiReq sends one station or client verb with its values and reads netd's answer.
func CallWifiReq(ctx context.Context, dial Dial, clk clock.Clock, r WifiRequest) (WifiReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return WifiReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(wifiOpBound + ioBound))
	b, _ := json.Marshal(r) // #nosec G117 -- the passphrase goes to netd's root-only socket, the purpose of the call
	if _, err := c.Write(append(b, '\n')); err != nil {
		return WifiReply{}, err
	}
	var a struct {
		WifiReply
		Refused string `json:"refused"`
	}
	if err := json.NewDecoder(c).Decode(&a); err != nil {
		return WifiReply{}, err
	}
	if a.Refused != "" {
		return WifiReply{}, ErrRefused
	}
	return a.WifiReply, nil
}

// wifiPlan reads [wifi] and [wifi_uplink] of root's file and the [network] Wi-Fi keys with the
// web's values (netcfg.go).
func (n *netCtl) wifiPlan() (wifi.Plan, error) {
	w, c1 := speedconf.SectionValues(n.root, "wifi", wifi.KeysWifi)
	u, c2 := speedconf.SectionValues(n.root, "wifi_uplink", wifi.KeysUplink)
	for _, c := range []string{c1, c2} {
		if c != "" {
			return wifi.Plan{}, fmt.Errorf("settings: %s", c)
		}
	}
	nv, _, err := netValues(n.root, n.store, wifi.KeysNetwork)
	if err != nil {
		return wifi.Plan{}, err
	}
	p, err := wifi.Load(w, u, nv)
	if err == nil && p.AP != nil && p.Country == "" && n.geo != nil {
		// "auto": the access point starts with the public address's country (Python geoip.py).
		p.Country = n.geo.Peek()
	}
	return p, err
}

// apLink is the access point's interface while the plan has one and no other manager holds it.
func (n *netCtl) apLink() string {
	p, err := n.wifiPlan()
	if err != nil || p.AP == nil || p.Manage == "" {
		return ""
	}
	ifi, err := net.InterfaceByName(p.Manage)
	if err != nil || wifi.Foreign(os.DirFS("/"), p.Manage, ifi.Index) != "" {
		return ""
	}
	return p.Manage
}

// wpaBinary is the first wpa_supplicant of the usual places ("" none: the station fails with
// not_started).
func wpaBinary() string {
	for _, p := range []string{"/usr/sbin/wpa_supplicant", "/sbin/wpa_supplicant", "/usr/bin/wpa_supplicant"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return "/usr/sbin/wpa_supplicant"
}

// newStation is the system's station over the settings of n.
func newStation(n *netCtl, router func() bool, clk clock.Clock, logf func(string)) *stationCtl {
	idx := func(name string) (int, error) {
		ifi, err := net.InterfaceByName(name)
		if err != nil {
			return 0, err
		}
		return ifi.Index, nil
	}
	st := wifi.New(wifi.Paths{Dir: StationDir, Root: "/", Binary: wpaBinary()}, clk, nil, idx)
	c := &stationCtl{st: st, plan: n.wifiPlan, router: router, saved: &savedStore{file: SavedFile}, clk: clk, logf: logf,
		pendFile: WifiPendingFile}
	c.restorePending()
	return c
}
