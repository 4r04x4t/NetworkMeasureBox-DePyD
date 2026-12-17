//go:build !router

package fulld

import (
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/probe/engine"
)

func probeConfKeys() []string {
	return []string{"targets", "ping_interval_ms", "outage_loss_seconds", "socket_buffer_kb", "batch_flush_sec"}
}

type probeSettings struct {
	targets         []netip.Addr
	interval        time.Duration
	outageThreshold time.Duration
	rcvBuf          int
	flush           time.Duration
}

// probeSettings reads [probe] keys from root's nmb.conf over the full-profile defaults.
// Invalid or out-of-range values keep the corresponding default so a bad edit never stops probing.
func (p Places) probeSettings() probeSettings {
	ps := probeSettings{
		targets:  Targets(),
		interval: probeInterval,
		rcvBuf:   probeRcvBuf,
		flush:    historyFlush,
	}
	v, code := speedconf.SectionValues(p.speedconfSource(), "probe", probeConfKeys())
	if code != "" {
		return ps
	}
	if ts := parseProbeTargets(v["targets"]); len(ts) > 0 {
		ps.targets = ts
	}
	if ms, ok := parseBoundedFloat(v["ping_interval_ms"], 10, 60000); ok {
		d := time.Duration(math.Round(ms)) * time.Millisecond
		ps.interval = min(max(d, engine.MinInterval), engine.MaxInterval)
	}
	if sec, ok := parseBoundedFloat(v["outage_loss_seconds"], 1, 3600); ok {
		ps.outageThreshold = time.Duration(math.Round(sec*1000)) * time.Millisecond
	}
	if kb, ok := parseBoundedInt(v["socket_buffer_kb"], 16, 65536); ok {
		ps.rcvBuf = kb << 10
	}
	if sec, ok := parseBoundedFloat(v["batch_flush_sec"], 1, 300); ok {
		ps.flush = time.Duration(math.Round(sec*1000)) * time.Millisecond
	}
	return ps
}

func parseProbeTargets(raw string) []netip.Addr {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	for _, part := range strings.Split(raw, ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(part))
		if err != nil {
			return nil
		}
		a = a.Unmap()
		if !validProbeTarget(a) {
			return nil
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
		if len(out) > engine.MaxTargets {
			return nil
		}
	}
	return out
}

func validProbeTarget(a netip.Addr) bool {
	bcast := netip.AddrFrom4([4]byte{255, 255, 255, 255})
	return a.IsValid() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast() &&
		!a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast() && a != bcast && a.Zone() == ""
}

func parseBoundedFloat(raw string, lo, hi float64) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < lo || f > hi {
		return 0, false
	}
	return f, true
}

func parseBoundedInt(raw string, lo, hi int) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}
