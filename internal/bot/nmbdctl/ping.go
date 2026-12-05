package nmbdctl

import (
	"context"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"

	"nmb/internal/bot/nmbdlink"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// The probe's members of nmbd's status record (internal/routerd/measurestatus.go): probe_targets,
// then for target i probe_<i> = "<addr> sent <n> lost <n>[ rtt_us <min>/<avg>/<max>/<p95>]..."
// of its latest minute (absent for a minute without samples). /ping reads these and nothing else.
const (
	maxTargets     = 16
	maxProbeBytes  = 256
	probeTargetsAt = "probe_targets"
)

// PingRow is one probe target's latest minute.
type PingRow struct {
	Addr netip.Addr
	// Measured: the minute had samples; Sent and Lost count them.
	Measured   bool
	Sent, Lost int64
	// AvgUs is the mean round trip time in µs; nil when no answer came.
	AvgUs *int64
}

// Ping gives the probe targets' latest minutes from nmbd's status record; ok is false when
// there is no fresh record.
func (l Link) Ping(ctx context.Context) ([]PingRow, bool) {
	root, err := statefile.OpenRoot("RUN", l.Folder.Root, l.Folder.RootRule)
	if err != nil {
		return nil, false
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Sub(l.Folder.Name, l.Folder.Rule)
	if err != nil {
		return nil, false
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(ctx, l.Clock, ipc.ComponentTarget(dir, l.Folder.Rule.UID), []ipc.Spec{{Name: status.VerbGet}})
	if err != nil {
		return nil, false
	}
	defer func() { _ = cl.Close() }()
	view := status.Get(ctx, l.Clock, cl, nmbdlink.Component)
	if !view.Known {
		return nil, false
	}
	return ParsePing(view.Record.Details)
}

// ParsePing reads the probe members of a record's details. A target whose member is not of its
// form is left out; a count outside 1..maxTargets gives no rows.
func ParsePing(details []byte) ([]PingRow, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(details, &m) != nil || m == nil {
		return nil, false
	}
	var n int64
	if json.Unmarshal(m[probeTargetsAt], &n) != nil || n < 0 || n > maxTargets {
		return nil, true
	}
	var out []PingRow
	for i := int64(1); i <= n; i++ {
		var line string
		raw := m["probe_"+strconv.FormatInt(i, 10)]
		if len(raw) == 0 || len(raw) > 2*maxProbeBytes || json.Unmarshal(raw, &line) != nil || len(line) > maxProbeBytes {
			continue
		}
		if r, ok := parseProbeLine(line); ok {
			out = append(out, r)
		}
	}
	return out, true
}

// parseProbeLine reads "<addr> sent <n> lost <n>[ rtt_us a/b/c/d]..." strictly enough: the
// address, the two counts (lost at most sent) and the mean when present.
func parseProbeLine(line string) (PingRow, bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[1] != "sent" || f[3] != "lost" {
		return PingRow{}, false
	}
	addr, err := netip.ParseAddr(f[0])
	if err != nil || addr.Zone() != "" {
		return PingRow{}, false
	}
	sent, err1 := strconv.ParseInt(f[2], 10, 64)
	lost, err2 := strconv.ParseInt(f[4], 10, 64)
	if err1 != nil || err2 != nil || sent < 1 || sent > maxSafe || lost < 0 || lost > sent {
		return PingRow{}, false
	}
	r := PingRow{Addr: addr, Measured: true, Sent: sent, Lost: lost}
	for i := 5; i+1 < len(f); i += 2 {
		if f[i] != "rtt_us" {
			continue
		}
		avg, ok := parseRTTMean(f[i+1])
		if !ok {
			return PingRow{}, false
		}
		r.AvgUs = &avg
	}
	return r, true
}

// parseRTTMean reads the mean of "min/avg/max/mdev" in microseconds, within maxRTTUs.
func parseRTTMean(v string) (int64, bool) {
	parts := strings.Split(v, "/")
	if len(parts) != 4 {
		return 0, false
	}
	avg, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || avg < 0 || avg > maxRTTUs {
		return 0, false
	}
	return avg, true
}

// maxRTTUs bounds a round trip time (one hour).
const maxRTTUs = 3_600_000_000
