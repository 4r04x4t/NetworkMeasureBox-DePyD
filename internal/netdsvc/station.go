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
	Op string `json:"op"`
}

// WifiReply is the station's answer: its state after the verb, or a refusal code.
type WifiReply struct {
	Station wifi.Status `json:"station"`
	Error   string      `json:"error,omitempty"` // not_running, failed
}

// stationCtl keeps the station on the settings: it reads the plan at start, every 30 s and
// before a connect, and applies it when it changed.
type stationCtl struct {
	st   *wifi.Station
	plan func() (wifi.Plan, error)
	mu   sync.Mutex
	sum  [32]byte
	set  bool
}

func (c *stationCtl) sync(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, err := c.plan()
	if err == nil && c.set && p.Sum == c.sum {
		return
	}
	c.st.Apply(ctx, p, err)
	if err == nil {
		c.sum, c.set = p.Sum, true
	}
}

func (c *stationCtl) run(ctx context.Context, clk clock.Clock) {
	c.sync(ctx)
	t := clk.NewTicker(stationEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			c.st.Stop()
			return
		case <-t.C():
			c.sync(ctx)
		}
	}
}

// call runs one verb.
func (c *stationCtl) call(ctx context.Context, r WifiRequest) WifiReply {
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
	rep := WifiReply{Station: c.st.Refresh(ctx)}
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
	if s.Station == nil || d.Decode(&r) != nil || d.More() || (r.Op != OpWifiScan && r.Op != OpWifiConnect && r.Op != OpWifiDisconnect) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), wifiOpBound)
	defer cancel()
	b, _ := json.Marshal(s.Station(ctx, r)) // plain types
	return b
}

// CallWifiOp sends one station verb and reads netd's answer.
func CallWifiOp(ctx context.Context, dial Dial, clk clock.Clock, op string) (WifiReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return WifiReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(wifiOpBound + ioBound))
	b, _ := json.Marshal(WifiRequest{Op: op})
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

// stationPlan reads the three sections of root's file.
func stationPlan() (wifi.Plan, error) {
	src := speedconf.Source{Folder: ConfFolder}
	w, c1 := speedconf.SectionValues(src, "wifi", wifi.KeysWifi)
	u, c2 := speedconf.SectionValues(src, "wifi_uplink", wifi.KeysUplink)
	n, c3 := speedconf.SectionValues(src, "network", wifi.KeysNetwork)
	for _, c := range []string{c1, c2, c3} {
		if c != "" {
			return wifi.Plan{}, fmt.Errorf("settings: %s", c)
		}
	}
	return wifi.Load(w, u, n)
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

// newStation is the system's station.
func newStation() *stationCtl {
	idx := func(name string) (int, error) {
		ifi, err := net.InterfaceByName(name)
		if err != nil {
			return 0, err
		}
		return ifi.Index, nil
	}
	st := wifi.New(wifi.Paths{Dir: StationDir, Root: "/", Binary: wpaBinary()}, nil, idx)
	return &stationCtl{st: st, plan: stationPlan}
}
