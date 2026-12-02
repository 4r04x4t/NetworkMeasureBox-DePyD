package log

import "nmb/internal/status"

// Details are the members of the log component's status details (C-03's
// spec/status/log.schema.json, requested in the notes; T-C03-42, REQ-TS-0276): lines, drops and
// failures per sink, rotations, and per component the level, the file and tail facts with the
// writes to persistent roots; the remote sink adds details.remote.
func (c *Core) Details() []status.Member {
	c.mu.Lock()
	states := append([]*compState(nil), c.order...)
	ring := map[string]any{"lines": c.ring.low.n + c.ring.high.n, "bytes": c.ring.low.bytes + c.ring.high.bytes,
		"newest_seq": c.ring.newest}
	c.mu.Unlock()
	fails := c.failures.snapshot()
	sinks := map[string]any{}
	for id := range sinkCount {
		s := map[string]any{"dropped": c.count.dropped[id].Load(), "failed": fails[id].Failed}
		if fails[id].Failed > 0 {
			s["last_code"], s["since_ts"] = fails[id].LastCode, fails[id].SinceTS
		}
		sinks[id.String()] = s
	}
	comps := make([]any, 0, len(states))
	for _, st := range states {
		comps = append(comps, st.details())
	}
	out := []status.Member{
		{Name: "lines", Value: c.count.lines.Load()},
		{Name: "bad_events", Value: c.count.badEvents.Load()},
		{Name: "rotations", Value: c.count.rotations.Load()},
		{Name: "ring", Value: ring},
		{Name: "sinks", Value: sinks},
		{Name: "components", Value: comps},
	}
	if r := c.remoteSink(); r != nil {
		out = append(out, status.Member{Name: "remote", Value: r.Details()})
	}
	return out
}

func (st *compState) details() map[string]any {
	ls := st.level.state()
	d := map[string]any{"comp": st.comp.code, "level": ls.Level.String()}
	if ls.HasUntil {
		d["level_until_ts"] = ls.UntilTS
	}
	if note := levelNote(st.level.configured()); note != "" {
		d["level_note"] = note
	}
	file := map[string]any{"on": false}
	if st.file != nil {
		b, share := st.file.state()
		file = map[string]any{"on": b.Enabled, "bytes": b.FileBytes, "backups": b.Backups, "share_pct": share}
		if !b.Enabled {
			file["off"] = b.OffReason
		}
	} else {
		file["off"] = st.fileOff
	}
	d["file"] = file
	tail := map[string]any{"on": st.tail != nil}
	if st.tail != nil {
		tail["persist_ops"], tail["persist_bytes"] = st.tail.ops.Load(), st.tail.written.Load()
		tail["pending_flushes"] = st.tail.pendings.Load()
	} else {
		tail["off"] = st.tailOff
	}
	d["tail"] = tail
	return d
}
