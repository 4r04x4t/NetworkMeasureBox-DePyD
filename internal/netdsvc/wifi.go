//go:build !router

package netdsvc

import (
	"bufio"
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
}

// WifiStatus is the answer of "wifi"; State is ok, none (no Wi-Fi in the kernel or no
// interface) or failed.
type WifiStatus struct {
	State  string      `json:"state"`
	Ifaces []WifiIface `json:"ifaces,omitempty"`
	// Station is netd's own station on [wifi] manage (brief N-07); nil where none is wired.
	Station *wifi.Status `json:"station,omitempty"`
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
	Close() error
}

// openWifi opens the real backend; a seam for the tests.
var openWifi = func(ctx context.Context) (wifiReader, error) { return nl80211.Open(ctx) }

// ReadWifi reads the Wi-Fi state once; the socket lives for this read only.
func ReadWifi(ctx context.Context) WifiStatus {
	b, err := openWifi(ctx)
	if err != nil {
		return WifiStatus{State: WifiNone} // no cfg80211: nothing to show
	}
	defer func() { _ = b.Close() }()
	ifs, err := b.Interfaces(ctx)
	if err != nil {
		return WifiStatus{State: WifiFailed}
	}
	if len(ifs) == 0 {
		return WifiStatus{State: WifiNone}
	}
	sort.Slice(ifs, func(i, j int) bool { return ifs[i].Index < ifs[j].Index })
	out := WifiStatus{State: WifiOK}
	for _, x := range ifs[:min(len(ifs), maxWifiIfaces)] {
		w := WifiIface{Iface: x}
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

// CallWifi asks netd for the Wi-Fi state; the answer is bounded and read before the deadline.
func CallWifi(ctx context.Context, dial Dial, clk clock.Clock) (WifiStatus, error) {
	c, err := dial(ctx)
	if err != nil {
		return WifiStatus{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(ioBound))
	if _, err := c.Write([]byte(opWifi + "\n")); err != nil {
		return WifiStatus{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return WifiStatus{}, err
	}
	var st struct {
		WifiStatus
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &st); err != nil {
		return WifiStatus{}, err
	}
	if st.Refused != "" || st.State == "" {
		return WifiStatus{}, ErrRefused
	}
	return st.WifiStatus, nil
}

// wifi answers the verb.
func (s *Server) wifi() []byte {
	if s.Wifi == nil {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ioBound)
	defer cancel()
	b, _ := json.Marshal(s.Wifi(ctx)) // plain types
	return b
}
