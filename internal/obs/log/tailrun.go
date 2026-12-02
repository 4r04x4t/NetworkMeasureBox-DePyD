package log

import (
	"bytes"
	"encoding/json"
	"time"
)

// readFlush reads RUN/<comp>/flush.json of the current boot; a record of another boot, an unknown
// boot, a file that is absent or one with a stamp this library never writes is no record.
func (t *tailSink) readFlush() (flushRecord, bool) {
	if t.run == nil {
		return flushRecord{}, false
	}
	bs, ok := t.st.core.clk.Boot()
	var rec flushRecord
	if !ok || t.run.ReadJSON(flushFile, t.runRule, &rec) != nil || rec.Format != flushFormat ||
		rec.Boot != bs.Boot || !rec.stampsOK(bs.Ms) {
		return flushRecord{Format: flushFormat, Boot: bs.Boot}, false
	}
	return rec, true
}

// stampsOK: at most CleanFlushes stamps, each a moment of this boot that is not after now (the
// file is read back as untrusted input: a stamp in the future would hold back every crash flush of
// the boot, a huge one would overflow the hour's arithmetic).
func (r flushRecord) stampsOK(now int64) bool {
	if len(r.CleanFlushMono) > CleanFlushes || r.LastFlushMono != nil && !inBoot(*r.LastFlushMono, now) {
		return false
	}
	for _, s := range r.CleanFlushMono {
		if !inBoot(s, now) {
			return false
		}
	}
	return true
}

func inBoot(ms, now int64) bool { return ms >= 0 && ms <= now }

// allowed applies the bounds of brief 3.5.4 (b) and (c).
func (t *tailSink) allowed(kind int, rec flushRecord, ok bool) bool {
	if t.run == nil {
		return true
	}
	bs, known := t.st.core.clk.Boot()
	if !known {
		return false // the bound cannot be checked: the lines wait in RAM
	}
	if kind == stopCrash {
		return !ok || rec.LastFlushMono == nil ||
			time.Duration(bs.Ms-*rec.LastFlushMono)*time.Millisecond >= CrashEvery
	}
	return !ok || recent(rec.CleanFlushMono, bs.Ms) < CleanFlushes
}

// recent counts the stamps of the last hour.
func recent(stamps []int64, now int64) int {
	n := 0
	for _, s := range stamps {
		if time.Duration(now-s)*time.Millisecond < hour {
			n++
		}
	}
	return n
}

// noteFlush records a persistent flush in RUN/<comp>/flush.json (tmpfs).
func (t *tailSink) noteFlush(clean bool) {
	if t.run == nil {
		return
	}
	bs, ok := t.st.core.clk.Boot()
	if !ok {
		return
	}
	rec, _ := t.readFlush()
	kept := make([]int64, 0, CleanFlushes)
	for _, s := range rec.CleanFlushMono {
		if time.Duration(bs.Ms-s)*time.Millisecond < hour {
			kept = append(kept, s)
		}
	}
	if clean {
		kept = append(kept, bs.Ms)
	}
	if len(kept) > CleanFlushes {
		kept = kept[len(kept)-CleanFlushes:]
	}
	now := bs.Ms
	rec = flushRecord{Format: flushFormat, Boot: bs.Boot, CleanFlushMono: kept, LastFlushMono: &now}
	if data, err := marshalCompact(rec); err == nil {
		_ = t.run.WriteAtomic(flushFile, data, t.runRule)
	}
}

// toPending keeps lines for the next start in RUN/<comp>/tail.pending (tmpfs, at most 64 KiB, the
// newest kept): a loop of restarts writes the card at most at its bounds and loses nothing while
// RUN is kept.
func (t *tailSink) toPending(data []byte) {
	t.pendings.Add(1)
	if t.run == nil {
		return
	}
	rule := t.runRule
	rule.MaxBytes = TailBufMax
	old, _ := t.run.Read(pendingFile, rule)
	all := newestLines(append(old, data...), TailBufMax)
	_ = t.run.WriteAtomic(pendingFile, all, rule)
}

// takePending takes the lines an earlier stop or crash kept into the buffer: only lines of this
// library (pendingLines); the others are counted into the next tail_dropped line.
func (t *tailSink) takePending() {
	if t.run == nil {
		return
	}
	rule := t.runRule
	rule.MaxBytes = TailBufMax
	data, err := t.run.Read(pendingFile, rule)
	if err != nil {
		return
	}
	kept, bad := pendingLines(data)
	t.add(kept)
	if bad > 0 {
		t.mu.Lock()
		t.dropped += bad
		t.mu.Unlock()
	}
	_ = t.run.Remove(pendingFile)
}

// pendingLines keeps the lines of tail.pending that are lines of this library: a JSON object of
// at most LineMax bytes with its "\n" and no character below U+0020 (the encoder escapes each).
// The file is read back at the next start as untrusted input (brief C-03 7): a damaged or planted
// line, or a part line at the end, never reaches the persistent tail. The kept lines were
// scrubbed when they were encoded and are not scrubbed again.
func pendingLines(data []byte) (kept []byte, bad int64) {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return kept, bad + 1
		}
		l := data[:i]
		data = data[i+1:]
		if i+1 > LineMax || i < 2 || l[0] != '{' || hasControl(l) || !json.Valid(l) {
			bad++
			continue
		}
		kept = append(append(kept, l...), '\n')
	}
	return kept, bad
}

func hasControl(b []byte) bool {
	for _, c := range b {
		if c < 0x20 {
			return true
		}
	}
	return false
}
