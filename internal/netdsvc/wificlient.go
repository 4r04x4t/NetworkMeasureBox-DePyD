//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/netd/wifi"
	"nmb/netd/mode"
)

// The Wi-Fi client verbs (package WIFI-CLIENT), from root and nmbd: join a network the owner
// picked (scanned, hidden or saved), confirm the join, and the saved networks. The passphrase
// crosses the socket once, on wifi.join, from nmbd's peer-checked connection; it is kept in
// SavedFile (root only, 0600) and is never in an answer or a log line.
const (
	OpWifiJoin     = "wifi.join"
	OpWifiConfirm  = "wifi.confirm"
	OpWifiSaved    = "wifi.saved"
	OpWifiActivate = "wifi.saved.activate" // #nosec G101 -- a verb name, not a credential
	OpWifiDelete   = "wifi.saved.delete"   // #nosec G101 -- a verb name, not a credential
	// SavedFile holds the saved networks with their passphrases.
	SavedFile = "/var/lib/nmb-netd/wifi-saved.json"
	maxSaved  = 16
	savedMax  = 8192
)

// The refusal codes of the client verbs (WifiReply.Error).
const (
	ErrCodeBadNetwork = "bad_network"     // the name or passphrase fails its checks
	ErrCodeOpenTick   = "open_not_ticked" // no passphrase and the open network was not ticked
	ErrCodeAPMode     = "access_point"    // the interface serves the access point
	ErrCodePending    = "confirm_pending" // a join waits for its confirm
	ErrCodeNoPending  = "nothing_pending"
	ErrCodeNotSaved   = "not_saved"
	ErrCodeSaveFailed = "save_failed"
	ErrCodeSavedFull  = "saved_full"
)

// SavedNet is a saved network as answered: never its passphrase.
type SavedNet struct {
	SSID   string `json:"ssid"`
	Open   bool   `json:"open"`
	Hidden bool   `json:"hidden,omitempty"`
}

// savedStore is the saved networks' file.
type savedStore struct {
	file string
	mu   sync.Mutex
}

func (s *savedStore) load() []wifi.Network {
	b, err := readBounded(s.file, savedMax)
	var out []wifi.Network
	if err != nil || json.Unmarshal(b, &out) != nil {
		return nil
	}
	out = slices.DeleteFunc(out, func(n wifi.Network) bool { return n.Check() != nil })
	return out[:min(len(out), maxSaved)]
}

// put adds or replaces n by its name.
func (s *savedStore) put(n wifi.Network) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.load()
	i := slices.IndexFunc(list, func(x wifi.Network) bool { return x.SSID == n.SSID })
	switch {
	case i >= 0:
		list[i] = n
	case len(list) >= maxSaved:
		return ErrCodeSavedFull
	default:
		list = append(list, n)
	}
	if writeJSON(s.file, list) != nil {
		return ErrCodeSaveFailed
	}
	return ""
}

func (s *savedStore) find(ssid string) (wifi.Network, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.load() {
		if n.SSID == ssid {
			return n, true
		}
	}
	return wifi.Network{}, false
}

func (s *savedStore) remove(ssid string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.load()
	next := slices.DeleteFunc(slices.Clone(list), func(x wifi.Network) bool { return x.SSID == ssid })
	if len(next) == len(list) {
		return ErrCodeNotSaved
	}
	if writeJSON(s.file, next) != nil {
		return ErrCodeSaveFailed
	}
	return ""
}

func (s *savedStore) view() []SavedNet {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []SavedNet{}
	for _, n := range s.load() {
		out = append(out, SavedNet{SSID: n.SSID, Open: n.Open(), Hidden: n.Hidden})
	}
	return out
}

// joinPending is a join that took the station off a network it was connected to: unless
// confirmed before the deadline, the station goes back to prev (mode.DefaultDeadline, 300 s,
// the same confirm time as a mode or network change).
type joinPending struct {
	prev     wifi.Network
	deadline clock.Mono
	by       int64 // wall seconds, for the page
}

// joinNet is the network of a wifi.join request, or the refusal code.
func joinNet(r WifiRequest) (wifi.Network, string) {
	n := wifi.Network{SSID: r.SSID, Pass: wifi.Secret(r.Pass), Hidden: r.Hidden}
	switch {
	case n.Check() != nil:
		return wifi.Network{}, ErrCodeBadNetwork
	case n.Open() && !r.Open:
		return wifi.Network{}, ErrCodeOpenTick
	case !n.Open() && r.Open:
		return wifi.Network{}, ErrCodeBadNetwork
	}
	return n, ""
}

// client runs the client verbs; it returns the refusal code ("" done).
func (c *stationCtl) client(ctx context.Context, r WifiRequest, rep *WifiReply) string {
	switch r.Op {
	case OpWifiSaved:
		rep.Saved = c.saved.view()
		return ""
	case OpWifiDelete:
		return c.saved.remove(r.SSID)
	case OpWifiConfirm:
		return c.confirm()
	case OpWifiActivate:
		n, ok := c.saved.find(r.SSID)
		if !ok {
			return ErrCodeNotSaved
		}
		return c.join(ctx, n, rep)
	}
	n, code := joinNet(r)
	if code != "" {
		return code
	}
	if r.Save {
		if code := c.saved.put(n); code != "" {
			return code
		}
	}
	return c.join(ctx, n, rep)
}

// join joins n; when the station was connected, the join waits for its confirm.
func (c *stationCtl) join(ctx context.Context, n wifi.Network, rep *WifiReply) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending != nil {
		return ErrCodePending
	}
	c.st.Refresh(ctx)
	prev, connected := c.st.Current()
	if err := c.st.Join(ctx, n); err != nil {
		return stationCode(err)
	}
	if connected {
		c.pending = &joinPending{prev: prev, deadline: c.clk.Mono().Add(mode.DefaultDeadline),
			by: c.clk.Wall().Add(mode.DefaultDeadline).Unix()}
		c.savePending()
		rep.ConfirmBy = c.pending.by
	}
	return ""
}

func (c *stationCtl) confirm() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		return ErrCodeNoPending
	}
	c.pending = nil
	c.dropPending()
	return ""
}

// revertDue goes back to the previous network when a join's confirm time ran out.
func (c *stationCtl) revertDue(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil || c.clk.Mono().Before(c.pending.deadline) {
		return
	}
	prev := c.pending.prev
	c.pending = nil
	c.dropPending()
	msg := "wifi_join_reverted"
	if c.st.Join(ctx, prev) != nil {
		msg = "wifi_join_revert_failed"
	}
	if c.logf != nil {
		c.logf(msg)
	}
}

// pendingBy is the confirm deadline of a waiting join (0 none).
func (c *stationCtl) pendingBy() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		return 0
	}
	return c.pending.by
}

func stationCode(err error) string {
	switch {
	case errors.Is(err, wifi.ErrNotRunning):
		return "not_running"
	case errors.Is(err, wifi.ErrAPMode):
		return ErrCodeAPMode
	case errors.Is(err, wifi.ErrSSID), errors.Is(err, wifi.ErrPass):
		return ErrCodeBadNetwork
	}
	return "failed"
}

// isClientOp says whether op is one of this file's verbs.
func isClientOp(op string) bool {
	return slices.Contains([]string{OpWifiJoin, OpWifiConfirm, OpWifiSaved, OpWifiActivate, OpWifiDelete}, op)
}
