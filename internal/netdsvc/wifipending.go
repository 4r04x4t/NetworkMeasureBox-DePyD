//go:build !router

package netdsvc

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"nmb/internal/netd/wifi"
	"nmb/netd/mode"
)

// A waiting join survives a restart of nmb-netd (package LEFTOVERS-1 item 5): the network to go
// back to and the confirm time (wall seconds) are kept in WifiPendingFile (root only, 0600, as
// SavedFile: it holds the previous network's passphrase). At start a kept join waits again for
// the time left, at most mode.DefaultDeadline, so the 300 s undo still happens; a file that does
// not parse or names no valid network is removed and nothing waits.

// WifiPendingFile is the waiting join's state file.
const WifiPendingFile = "/var/lib/nmb-netd/wifi-pending.json"

const wifiPendingMax = 1024

// keptJoin is the state file's form.
type keptJoin struct {
	Prev wifi.Network `json:"prev"`
	By   int64        `json:"by"`
}

// savePending writes the waiting join; a failure is logged, the join still waits in memory.
func (c *stationCtl) savePending() {
	if c.pendFile == "" || c.pending == nil {
		return
	}
	if writeJSON(c.pendFile, keptJoin{Prev: c.pending.prev, By: c.pending.by}) != nil && c.logf != nil {
		c.logf("wifi_pending_save_failed")
	}
}

// dropPending removes the state file.
func (c *stationCtl) dropPending() {
	if c.pendFile == "" {
		return
	}
	if err := os.Remove(c.pendFile); err != nil && !errors.Is(err, os.ErrNotExist) && c.logf != nil {
		c.logf("wifi_pending_remove_failed")
	}
}

// restorePending takes a kept join back at start.
func (c *stationCtl) restorePending() {
	if c.pendFile == "" {
		return
	}
	b, err := readBounded(c.pendFile, wifiPendingMax)
	if err != nil {
		return
	}
	var k keptJoin
	if json.Unmarshal(b, &k) != nil || k.Prev.Check() != nil || k.By <= 0 {
		c.dropPending()
		return
	}
	left := time.Duration(k.By-c.clk.Wall().Unix()) * time.Second
	left = min(max(left, 0), mode.DefaultDeadline)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = &joinPending{prev: k.Prev, deadline: c.clk.Mono().Add(left), by: c.clk.Wall().Add(left).Unix()}
}
