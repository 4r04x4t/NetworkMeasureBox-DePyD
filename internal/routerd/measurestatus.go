package routerd

import (
	"strconv"
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/status"
)

// What the status record and the log show of the probe (package M-01, router addendum). The
// details carry, after the daemon's own members: probe (ok, or the reason the IPv4 socket is
// not open), probe_stamps (new, old, none), probe_targets, probe_minutes (minutes finished),
// probe_minute (the start of the latest finished minute, RFC 3339 UTC), one probe_<n> per
// target (n from 1) with that target's latest minute in the words of probeLine, probe_store
// (usb or ram), and the counters that are not 0. A value that is not known is left out.

// Events, codes and the status error of the probe.
const (
	eventProbeUnavailable = "probe_unavailable"
	errProbeUnavailable   = "probe_unavailable"
	reasonProbeConfig     = "config"
	stateProbeOK          = "ok"
)

// measureMembers are the probe's members of the details.
func (dm *daemon) measureMembers() []status.Member {
	ms := dm.measure
	if ms == nil {
		return nil
	}
	snap := ms.eng.Stats().Snapshot()
	rec := ms.rec.snapshot()
	var m []status.Member
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	sk := snap.Sockets[0]
	probe := stateProbeOK
	if !sk.Open {
		probe = sk.Reason
	}
	add("probe", probe)
	if sk.Open {
		add("probe_stamps", sk.Stamps.Code())
	}
	add("probe_targets", int64(len(snap.Targets)))
	add("probe_minutes", int64(snap.Minutes)) // #nosec G115 -- a count of minutes
	if latest, ok := latestMinute(snap); ok {
		add("probe_minute", time.Unix(latest*60, 0).UTC().Format(time.RFC3339))
	}
	for i, t := range snap.Targets {
		if t.HasLast {
			add("probe_"+strconv.Itoa(i+1), probeLine(t))
		}
	}
	if rec.store != storeNone {
		add("probe_store", string(rec.store))
	}
	if snap.SendError != "" {
		add("probe_send_error", snap.SendError) // the errno code of the last send that failed
	}
	counters := []struct {
		name string
		n    uint64
	}{{"probe_ram_write_errors", rec.ramErrors}, {"probe_usb_write_errors", rec.dataErrors},
		{"probe_minutes_dropped", ms.dropped.Load()}, {"probe_unsendable", unsendable(snap)}, {"probe_ticks_skipped", snap.TicksSkipped},
		{"probe_foreign", snap.Foreign}, {"probe_late", snap.Late}, {"probe_duplicate", snap.Duplicate}}
	for _, c := range counters {
		if c.n > 0 {
			add(c.name, int64(min(c.n, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
		}
	}
	return m
}

// latestMinute is the newest finished minute of any target.
func latestMinute(s engine.Snapshot) (int64, bool) {
	var best int64
	found := false
	for _, t := range s.Targets {
		if t.HasLast && (!found || t.Last.Minute > best) {
			best, found = t.Last.Minute, true
		}
	}
	return best, found
}

// probeLine is one target's latest minute: "<address> sent <n> lost <n>", "unsendable <n>" when
// a send failed (requests that never left the box: neither sent nor lost), then, when measured,
// "rtt_us <min>/<avg>/<max>/<p95>", "jitter_us <n>" and "rfc3550_us <n>". At most 127 bytes.
func probeLine(t engine.TargetReading) string {
	s := t.Last
	b := t.Addr.AppendTo(nil)
	b = append(b, " sent "...)
	b = strconv.AppendInt(b, int64(s.Sent), 10)
	b = append(b, " lost "...)
	b = strconv.AppendInt(b, int64(s.Lost), 10)
	if s.Unsendable > 0 {
		b = strconv.AppendInt(append(b, " unsendable "...), int64(s.Unsendable), 10)
	}
	if s.HasRTT {
		b = append(b, " rtt_us "...)
		for i, v := range []uint32{s.Min, s.Avg, s.Max, s.P95} {
			if i > 0 {
				b = append(b, '/')
			}
			b = strconv.AppendUint(b, uint64(v), 10)
		}
	}
	b = appendFigure(b, " jitter_us ", s.Jitter, s.HasJitter)
	return string(appendFigure(b, " rfc3550_us ", s.RFC3550, s.HasRFC3550))
}

func appendFigure(b []byte, label string, v uint32, has bool) []byte {
	if !has {
		return b
	}
	return strconv.AppendUint(append(b, label...), uint64(v), 10)
}

// measureTick is the probe's part of a tick: a change of the socket's state is one line and
// the status error probe_unavailable while the IPv4 socket is not open; the first finished
// minute and a change of the place of the files are one line each.
func (dm *daemon) measureTick() {
	ms := dm.measure
	if ms == nil {
		return
	}
	snap := ms.eng.Stats().Snapshot()
	sk := snap.Sockets[0]
	if reason := sk.Reason; sk.Needed && !sk.Open && reason != ms.lastReason {
		ms.lastReason, ms.unavailableTS, dm.status.dirty = reason, dm.wallMs(), true
		dm.log.emit(record{level: levelWarn, event: eventProbeUnavailable, msg: "probe has no ICMP socket",
			values: []kv{{"reason", reason}}})
	} else if sk.Open && ms.lastReason != stateProbeOK {
		ms.lastReason, ms.unavailableTS, dm.status.dirty = stateProbeOK, 0, true
		dm.log.emit(record{level: levelInfo, event: "probe_socket_open", msg: "probe ICMP socket open",
			values: []kv{{"stamps", sk.Stamps.Code()}, {"rcvbuf", int64(sk.RcvBuf)}}})
	}
	if !ms.firstLogged && snap.Minutes > 0 {
		ms.firstLogged = true
		dm.logFirstMinute(snap)
	}
	if store := ms.rec.snapshot().store; store != ms.lastStore {
		ms.lastStore = store
		dm.log.emit(record{level: levelInfo, event: "probe_store", msg: "probe minutes stored", values: []kv{{"store", string(store)}}})
	}
}

// logFirstMinute writes one line with the first finished minute of each target that has one.
func (dm *daemon) logFirstMinute(snap engine.Snapshot) {
	var sent, lost int64
	for _, t := range snap.Targets {
		if t.HasLast {
			sent += int64(t.Last.Sent)
			lost += int64(t.Last.Lost)
		}
	}
	dm.log.emit(record{level: levelInfo, event: "probe_first_minute", msg: "first probe minute finished",
		values: []kv{{"sent", sent}, {"lost", lost}}})
}

// measureErrors is the probe's status error.
func (dm *daemon) measureErrors() []status.ErrorItem {
	if ms := dm.measure; ms != nil && ms.unavailableTS != 0 {
		return []status.ErrorItem{{Code: errProbeUnavailable, SinceTS: ms.unavailableTS}}
	}
	return nil
}

// unsendable is the requests of every target whose send failed since the start.
func unsendable(s engine.Snapshot) uint64 {
	var n uint64
	for _, t := range s.Targets {
		n += t.Unsendable
	}
	return n
}
