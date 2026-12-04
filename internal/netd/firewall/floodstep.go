package firewall

import (
	"context"
	"maps"
	"slices"

	"nmb/internal/clock"
	"nmb/platform/linux/nft"
)

// Flood states of the status.
const (
	FloodOff         = "off"
	FloodActive      = "active"
	FloodApplyFailed = "apply_failed"
	FloodVerifyFail  = "verify_failed"
)

// Flood alert bounds: a step's drops counted per minute; the alert rises at alertPerMin when
// that is also alertFactor times the quiet level before, and clears under half of alertPerMin.
const (
	alertPerMin = 6000 // 100 dropped packets a second
	alertFactor = 4
)

// FloodStatus is the flood table's part of the status (network page, nmbd's record, the bot).
type FloodStatus struct {
	State    string            `json:"state"`
	Mode     string            `json:"mode,omitempty"` // "router" or "host"
	Counters map[string]uint64 `json:"counters,omitempty"`
	Dropped  uint64            `json:"dropped"`        // every counter's packets
	PerMin   uint64            `json:"per_minute"`     // drops per minute at the newest step
	Alert    bool              `json:"possible_flood"` // the drop rate rose fast
	Alerts   uint64            `json:"alerts"`         // how often the alert rose since start
	Config   FloodConfig       `json:"config"`         // the bounds in use
}

// CounterReader reads a table's named counters (nft.Conn); a backend without it reports none.
type CounterReader interface {
	Counters(ctx context.Context, table string) (map[string]nft.Counts, error)
}

type floodState struct {
	applied string
	last    uint64
	lastAt  clock.Mono
	base    float64 // the quiet level, drops per minute
	alert   bool
	alerts  uint64
}

// floodStep keeps nmb_flood as the settings and the links say, then reads its counters. It
// runs whatever the enforce switch says: router mode always has it (flood_protect), standalone
// only when the owner switched host_filter on.
func (c *Controller) floodStep(ctx context.Context, links []Link) {
	cfg := DefaultFlood()
	if c.Flood != nil {
		cfg = c.Flood()
	}
	if c.vpn != nil {
		cfg.WGPort = c.vpn.Port
	}
	t := FloodModel(links, cfg, c.router != nil)
	fs := &FloodStatus{State: FloodOff, Config: withDefaults(cfg)}
	c.st.Flood = fs
	if t == nil {
		if c.flood.applied != "" && c.Backend.Remove(ctx, []string{TableFlood}) == nil {
			c.flood = floodState{alerts: c.flood.alerts}
		}
		fs.Alerts = c.flood.alerts
		return
	}
	fs.Mode = "host"
	if c.router != nil {
		fs.Mode = "router"
	}
	if text := nft.Text(*t); text != c.flood.applied {
		if err := c.Backend.Apply(ctx, []nft.Table{*t}); err != nil {
			fs.State = FloodApplyFailed
			return
		}
		c.flood.applied = text
	}
	if d, err := c.Backend.Verify(ctx, *t); d != "" || err != nil {
		fs.State = FloodVerifyFail
		c.flood.applied = "stale:" + c.flood.applied
		return
	}
	fs.State = FloodActive
	c.floodCounters(ctx, fs)
}

func (c *Controller) floodCounters(ctx context.Context, fs *FloodStatus) {
	cr, ok := c.Backend.(CounterReader)
	if !ok {
		return
	}
	got, err := cr.Counters(ctx, TableFlood)
	if err != nil {
		return
	}
	if c.router != nil { // closed ports: nmb_host's final drop
		if h, err := cr.Counters(ctx, TableHost); err == nil {
			maps.Copy(got, h)
		}
	}
	fs.Counters = map[string]uint64{}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		fs.Counters[k] = got[k].Packets
		fs.Dropped += got[k].Packets
	}
	c.floodRate(fs)
}

// floodRate works out the drops per minute since the step before and the alert.
func (c *Controller) floodRate(fs *FloodStatus) {
	f := &c.flood
	now := c.now()
	defer func() { f.last, f.lastAt, fs.Alert, fs.Alerts = fs.Dropped, now, f.alert, f.alerts }()
	if f.lastAt.IsZero() || fs.Dropped < f.last || now.IsZero() {
		return
	}
	el := now.Sub(f.lastAt).Minutes()
	if el <= 0 {
		return
	}
	rate := float64(fs.Dropped-f.last) / max(el, 1.0/60)
	fs.PerMin = uint64(rate)
	switch {
	case !f.alert && rate >= alertPerMin && rate >= alertFactor*f.base:
		f.alert = true
		f.alerts++
	case f.alert && rate < alertPerMin/2:
		f.alert = false
	}
	if !f.alert { // the quiet level follows slowly, never from a flood
		f.base = 0.8*f.base + 0.2*rate
	}
}

func (c *Controller) now() clock.Mono {
	if c.Clock == nil {
		return clock.Mono{}
	}
	return c.Clock.Mono()
}
