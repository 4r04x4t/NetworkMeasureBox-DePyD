package routerd

import (
	"strconv"
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/status"
)

// What the status record and the log show of the probe (package M-01, router addendum). The
// details carry, after the daemon's own members: probe (ok, or the reason the IPv4 socket is
// not open), probe_stamps (new, old, none), probe_targets, probe_minutes (target-minutes finished: one per
// target and minute with a sent request),
// probe_minute (the start of the latest finished minute, RFC 3339 UTC), one probe_<n> per
// target (n from 1) with that target's latest minute in the words of probeLine, probe_store
// (usb or ram), and the counters that are not 0. A value that is not known is left out.

// Events, codes and the status error of the probe.
const (
	eventProbeUnavailable = "probe_unavailable"
	errProbeUnavailable   = "probe_unavailable"
	errProbeNotMeasuring  = "probe_not_measuring"
	stateNotMeasuring     = "not_measuring"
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
	add("probe", ms.state(snap))
	if sk := snap.Sockets[0]; sk.Open {
		add("probe_stamps", sk.Stamps.Code())
	}
	add("probe_targets", int64(len(snap.Targets)))
	add("probe_minutes", int64(snap.Minutes)) // #nosec G115 -- a count of target-minutes
	if latest, ok := latestMinute(snap); ok {
		add("probe_minute", time.Unix(latest*60, 0).UTC().Format(time.RFC3339))
	}
	for i, t := range snap.Targets {
		n := "probe_" + strconv.Itoa(i+1)
		if t.HasLast {
			if t.Last.Sent > 0 { // a minute without samples has no row (brief 3.6.2), only its gaps
				add(n, probeLine(t))
			}
			if why := probeWhy(t.Last); why != "" {
				add(n+"_why", why)
			}
		}
		add(n+"_total", probeTotal(t))
	}
	if rec.store != storeNone {
		add("probe_store", dm.durable.placeCode(string(rec.store)))
	}
	if snap.SendError != "" {
		add("probe_send_error", snap.SendError) // the errno code of the last send that failed
	}
	for _, c := range probeCounters(snap, rec, ms.dropped.Load()) {
		if c.always || c.n > 0 {
			if c.name == dataWriteErrors {
				c.name = "probe_" + dm.durable.placeCode(string(storeUSB)) + "_write_errors"
			}
			add(c.name, int64(min(c.n, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
		}
	}
	return m
}

type probeCounter struct {
	name   string
	n      uint64
	always bool
}

// probeCounters are the counters of brief 3.9: the outcomes always, the rest when not 0.
func probeCounters(s engine.Snapshot, rec recView, minutesDropped uint64) []probeCounter {
	var sent, answered, timeout, unsendable, notMeasured uint64
	for _, t := range s.Targets {
		sent, answered, timeout = sent+t.Sent, answered+t.Answered, timeout+t.LostTimeout
		unsendable, notMeasured = unsendable+t.LostUnsendable, notMeasured+t.NotMeasured
	}
	return []probeCounter{{"probe_sent", sent, true}, {"probe_answered", answered, true}, {"probe_lost_timeout", timeout, true},
		{"probe_lost_unsendable", unsendable, true}, {"probe_not_measured", notMeasured, true},
		{"probe_dropped", s.OverCapacity, false}, {"probe_ticks_skipped", s.TicksSkipped, false}, {"probe_foreign", s.Foreign, false},
		{"probe_late", s.Late, false}, {"probe_duplicate", s.Duplicate, false}, {"probe_rtt_kernel", s.RTTKernel, false},
		{"probe_rtt_mono", s.RTTMono, false}, {"probe_minutes_dropped", minutesDropped, false},
		{"probe_ram_write_errors", rec.ramErrors, false}, {dataWriteErrors, rec.dataErrors, false}}
}

// dataWriteErrors is the counter of failed writes to the durable place, under the router's
// name; a profile with another code for the place has that code in the name (Durable).
const dataWriteErrors = "probe_usb_write_errors"

// probeTotal is one target's outcomes since the start.
func probeTotal(t engine.TargetReading) string {
	return string(labelled(nil, []string{"sent", "answered", "lost_timeout", "lost_unsendable", "not_measured"},
		[]uint64{t.Sent, t.Answered, t.LostTimeout, t.LostUnsendable, t.NotMeasured}))
}

// probeWhy says what the losses and the gaps of a target's latest minute were; "" when the
// minute had none.
func probeWhy(s minute.Summary) string {
	if s.Lost+s.NotMeasured+s.Dropped == 0 {
		return ""
	}
	b := labelled(nil, []string{"lost_timeout", "lost_unsendable", "not_measured", "dropped"},
		[]uint64{uint64(max(s.LostTimeout, 0)), uint64(max(s.LostUnsendable, 0)), uint64(max(s.NotMeasured, 0)), uint64(max(s.Dropped, 0))}) // #nosec G115 -- counts, not negative
	if s.Lost > 0 && s.LostUnsendable == s.Lost {
		b = append(b, " nothing_left_the_box"...)
	}
	return string(b)
}

// labelled appends "<label> <n>" pairs parted by one space (strconv only: the router does not
// touch fmt's code at run time).
func labelled(b []byte, labels []string, n []uint64) []byte {
	for i, l := range labels {
		if i > 0 {
			b = append(b, ' ')
		}
		b = strconv.AppendUint(append(append(b, l...), ' '), n[i], 10)
	}
	return b
}

// latestMinute is the newest finished minute of any target.
func latestMinute(s engine.Snapshot) (int64, bool) {
	var best int64
	found := false
	for _, t := range s.Targets {
		if t.HasLast && t.Last.Sent > 0 && (!found || t.Last.Minute > best) {
			best, found = t.Last.Minute, true
		}
	}
	return best, found
}

// probeLine is one target's latest minute: "<address> sent <n> lost <n>", then, when measured,
// "rtt_us <min>/<avg>/<max>/<p95>", "jitter_us <n>" and "rfc3550_us <n>". At most 116 bytes;
// why the losses happened is the member probe_<n>_why.
func probeLine(t engine.TargetReading) string {
	s := t.Last
	b := t.Addr.AppendTo(nil)
	b = append(b, " sent "...)
	b = strconv.AppendInt(b, int64(s.Sent), 10)
	b = append(b, " lost "...)
	b = strconv.AppendInt(b, int64(s.Lost), 10)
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
	dm.measuringTick(ms, snap)
	if !ms.firstLogged && snap.Minutes > 0 {
		ms.firstLogged = true
		dm.logFirstMinute(snap)
	}
	if store := ms.rec.snapshot().store; store != ms.lastStore {
		ms.lastStore = store
		dm.log.emit(record{level: levelInfo, event: "probe_store", msg: "probe minutes stored", values: []kv{{"store", dm.durable.placeCode(string(store))}}})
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

// measureErrors are the probe's status errors: no socket, or a socket that makes no sample.
func (dm *daemon) measureErrors() []status.ErrorItem {
	ms := dm.measure
	switch {
	case ms == nil:
		return nil
	case ms.unavailableTS != 0:
		return []status.ErrorItem{{Code: errProbeUnavailable, SinceTS: ms.unavailableTS}}
	case ms.notMeasuringTS != 0:
		return []status.ErrorItem{{Code: errProbeNotMeasuring, SinceTS: ms.notMeasuringTS}}
	}
	return nil
}

// state is the probe member: ok, the reason there is no socket, or not_measuring.
func (ms *measure) state(s engine.Snapshot) string {
	switch sk := s.Sockets[0]; {
	case !sk.Open && sk.Reason != "":
		return sk.Reason
	case ms.notMeasuringTS != 0:
		return stateNotMeasuring
	}
	return stateProbeOK
}

// samples is the requests of every target that became a sample.
func samples(s engine.Snapshot) uint64 {
	var n uint64
	for _, t := range s.Targets {
		n += t.Sent
	}
	return n
}

// measuringTick: a tick at which the open socket made no new sample since the tick before
// puts the probe into not_measuring (one line, the status error probe_not_measuring, the
// last send errno as the reason); the first new sample ends it (one line). A new errno code of
// a failed send is one line too.
func (dm *daemon) measuringTick(ms *measure, snap engine.Snapshot) {
	n := samples(snap)
	stalled := ms.ticked && snap.Sockets[0].Open && n == ms.lastSent
	ms.ticked, ms.lastSent = true, n
	if code := snap.SendError; code != "" && code != ms.lastSendError {
		ms.lastSendError = code
		dm.log.emit(record{level: levelWarn, event: "probe_send_failed", msg: "probe request could not be sent",
			values: []kv{{"errno", code}}})
	}
	switch {
	case stalled && ms.notMeasuringTS == 0:
		ms.notMeasuringTS, dm.status.dirty = dm.wallMs(), true
		reason := snap.SendError
		if reason == "" {
			reason = "no_samples"
		}
		dm.log.emit(record{level: levelWarn, event: "probe_not_measuring", msg: "probe makes no samples",
			values: []kv{{"reason", reason}}})
	case !stalled && ms.notMeasuringTS != 0 && n > 0:
		ms.notMeasuringTS, dm.status.dirty = 0, true
		dm.log.emit(record{level: levelInfo, event: "probe_measuring", msg: "probe makes samples again"})
	}
}
