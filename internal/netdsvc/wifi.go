//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"sort"

	"nmb/internal/clock"
	"nmb/internal/netd/wifi"
	"nmb/platform/linux/nl80211"
)

// opWifi is the read-only Wi-Fi verb (brief N-07a): the wireless interfaces, a station's link
// and the scan results the kernel holds. It changes nothing and starts no scan.
const opWifi = "wifi"

// WifiIface is one wireless interface with its link and the networks it has seen.
type WifiIface struct {
	nl80211.Iface
	Link nl80211.Link  `json:"link"`
	Scan []nl80211.BSS `json:"scan,omitempty"`
	// Radio is the radio's capabilities (package WIFI-CLIENT); nil when the kernel did not say.
	Radio *nl80211.Radio `json:"radio,omitempty"`
}

// WifiStatus is the answer of "wifi"; State is ok, none (no Wi-Fi in the kernel or no
// interface) or failed.
type WifiStatus struct {
	State  string      `json:"state"`
	Ifaces []WifiIface `json:"ifaces,omitempty"`
	// Station is netd's own station on [wifi] manage (brief N-07); nil where none is wired.
	Station *wifi.Status `json:"station,omitempty"`
	// Reg is the kernel's global regulatory domain (GAPS-6 item 3); nil: not read. nmbd's
	// sandbox has no NETLINK_GENERIC socket, so it learns the domain here.
	Reg *nl80211.Reg `json:"reg,omitempty"`
}

// The states of WifiStatus.
const (
	WifiOK     = "ok"
	WifiNone   = "none"
	WifiFailed = "failed"
)

// maxWifiIfaces bounds the answer (responseMax): a box has one or two radios.
const maxWifiIfaces = 4

// wifiReader is the backend's read side (nl80211.Backend; a fake in tests).
type wifiReader interface {
	Interfaces(ctx context.Context) ([]nl80211.Iface, error)
	Link(ctx context.Context, index int32) (nl80211.Link, error)
	Scan(ctx context.Context, index int32) ([]nl80211.BSS, error)
	Wiphys(ctx context.Context) ([]nl80211.Radio, error)
	RegDomain(ctx context.Context) (nl80211.Reg, error)
	Close() error
}

// openWifi is a seam for the tests: nil opens the real backend (set in no package initialisation,
// so starting the package opens nothing; F-06 5.8).
var openWifi func(ctx context.Context) (wifiReader, error)

// ReadWifi reads the Wi-Fi state once; the socket lives for this read only.
func ReadWifi(ctx context.Context) WifiStatus {
	open := openWifi
	if open == nil {
		open = func(ctx context.Context) (wifiReader, error) { return nl80211.Open(ctx) }
	}
	b, err := open(ctx)
	if err != nil {
		return WifiStatus{State: WifiNone} // no cfg80211: nothing to show
	}
	defer func() { _ = b.Close() }()
	var reg *nl80211.Reg
	if r, err := b.RegDomain(ctx); err == nil {
		reg = &r
	}
	ifs, err := b.Interfaces(ctx)
	if err != nil {
		return WifiStatus{State: WifiFailed, Reg: reg}
	}
	if len(ifs) == 0 {
		return WifiStatus{State: WifiNone, Reg: reg}
	}
	sort.Slice(ifs, func(i, j int) bool { return ifs[i].Index < ifs[j].Index })
	out := WifiStatus{State: WifiOK, Reg: reg}
	radios, _ := b.Wiphys(ctx) // capabilities are extra: an old kernel's refusal hides them only
	for _, x := range ifs[:min(len(ifs), maxWifiIfaces)] {
		w := WifiIface{Iface: x, Radio: radioOf(radios, x.Wiphy)}
		if x.Type == "station" {
			if w.Link, err = b.Link(ctx, x.Index); err != nil {
				return WifiStatus{State: WifiFailed}
			}
		}
		if w.Scan, err = b.Scan(ctx, x.Index); err != nil {
			w.Scan = nil // a monitor or a radio that is down has no scan list
		}
		sort.SliceStable(w.Scan, func(i, j int) bool { return w.Scan[i].SignalDBm > w.Scan[j].SignalDBm })
		out.Ifaces = append(out.Ifaces, w)
	}
	return out
}

func radioOf(radios []nl80211.Radio, wiphy uint32) *nl80211.Radio {
	for i := range radios {
		if radios[i].Wiphy == wiphy {
			r := radios[i]
			return &r
		}
	}
	return nil
}

// CallWifi asks netd for the Wi-Fi state; the answer is bounded and read before the deadline.
func CallWifi(ctx context.Context, dial Dial, clk clock.Clock) (WifiStatus, error) {
	var st WifiStatus
	if err := exchange(ctx, dial, clk, ioBound, []byte(opWifi), &st); err != nil {
		return WifiStatus{}, err
	}
	if st.State == "" {
		return WifiStatus{}, ErrRefused
	}
	return st, nil
}

// wifi answers the verb.
func (s *Server) wifi() []byte {
	if s.Wifi == nil {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), ioBound)
	defer cancel()
	b, _ := json.Marshal(s.Wifi(ctx)) // plain types
	return b
}
