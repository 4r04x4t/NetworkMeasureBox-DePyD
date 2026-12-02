package speedconf

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"nmb/internal/statefile"
)

// Reader is the daemon's reader of the merged settings (package RT-WEB-2, fix round 2, finding
// 3): every Read looks at both files afresh, and parses again only what changed. One parse of
// root's file costs far more memory than the board can give to every request of the web page
// (the key table, the line buffer); a Read that finds both files as they were allocates next to
// nothing.
//
// How "as it was" is decided, and why not by the file's stat: root's file is read whole at every
// Read through a small fixed buffer and hashed (the same FNV-1a sum the parse keeps as
// Settings.Sum), and the parse is reused only when the state, the reason and the sum are those
// of the kept one. Size and modification time cannot say that: the router's flash file system
// stamps whole seconds and the board has no battery clock, so an edit in place that keeps the
// size within one second (or after the clock was set back) would look unchanged. The bytes
// cannot look unchanged when they changed, short of a collision of the 64-bit sum; root's switch
// ([web] enabled, actions) therefore holds at the very next Read. The override (at most
// MaxOverrideBytes) is read whole and compared byte by byte with the kept one.
//
// The open checks (owner, mode, one link, size) run at every Read, as Read's do.
type Reader struct {
	src   Source
	ov    Overlay
	table *WebTable

	mu   sync.Mutex
	buf  [stampBuffer]byte
	have bool     // root holds a parse
	root Settings // root's file as last parsed
	size int      // and its size then
	// the override as last read (overrideRead's state and code, the bytes) and the merge of it
	merged bool
	ovRead string // overrideRead's state and code, as one text
	raw    []byte
	out    Settings
	// between runs between the hash and the parse of a changed file (the tests' own: a file
	// that changes right there)
	between func()
}

// stampBuffer is the buffer root's file is hashed through.
const stampBuffer = 512

// NewReader makes the reader of root's file at src with the override of ov over it.
//
//go:noinline
func NewReader(src Source, ov Overlay) *Reader {
	return &Reader{src: src, ov: ov, table: NewWebTable(ov.Limits)}
}

// Read is ReadMerged of the two files as they are now. The answer is the caller's own: its
// slices, its map and its lost line are copies, so that what a caller does with one answer is
// in no later one (fix round 3).
func (r *Reader) Read() Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readRoot()
	state, code := OverrideOff, ""
	var raw []byte
	if wantsOverride(&r.root, r.ov) {
		var err error
		raw, err = r.ov.Read()
		state, code = overrideRead(err)
	}
	if read := state + " " + code; !r.merged || read != r.ovRead || !bytes.Equal(raw, r.raw) {
		r.out = r.root
		applyOverride(&r.out, state, code, raw, r.table)
		r.ovRead = read
		if r.merged = len(raw) <= MaxOverrideBytes; r.merged { // a larger one (refused) is not kept
			r.raw = append(r.raw[:0], raw...)
		}
	}
	return r.out.clone()
}

// clone is s with its own slices, map and lost line.
func (s Settings) clone() Settings {
	s.Iperf.ExtraServers = cloneOf(s.Iperf.ExtraServers)
	s.Speedtest.MixedEngines = cloneOf(s.Speedtest.MixedEngines)
	s.Speedtest.LibreSpeed.Servers = cloneOf(s.Speedtest.LibreSpeed.Servers)
	s.Issues = cloneOf(s.Issues)
	if s.DataCap.ByType != nil {
		m := make(map[string]int64, len(s.DataCap.ByType))
		for k, v := range s.DataCap.ByType {
			m[k] = v
		}
		s.DataCap.ByType = m
	}
	if s.Lost != nil {
		lost := *s.Lost
		s.Lost = &lost
	}
	return s
}

// cloneOf is a copy of a slice; nil stays nil and an empty one stays empty.
func cloneOf[E any](s []E) []E {
	if s == nil {
		return nil
	}
	return append(make([]E, 0, len(s)), s...)
}

// stamp is what one pass over root's file's bytes says: the state, reason and sum a parse of
// these bytes gives (Settings.State, Reason, Sum), the file's size, and the longest of its lines
// that the dialect takes, with its line feed (a line over the dialect's limit is dropped by any
// parse and needs no room).
type stamp struct {
	state  State
	reason string
	sum    uint64
	size   int
	line   int
}

// readRoot parses root's file when it is not the one parsed last (another state, reason, sum
// or size). The parse's line buffer is the file's longest line, not the dialect's 64 KiB and
// not the file's size (fix round 3): what a parse costs does not grow with the file, only with
// the longest line root wrote. When the file changed between the hash and the parse, a line may
// have been cut by that buffer, so the parse is done again as Read does it.
func (r *Reader) readRoot() {
	st := r.stamp()
	if r.have && st.state == r.root.State && st.reason == r.root.Reason && st.sum == r.root.Sum && st.size == r.size {
		return
	}
	if r.between != nil {
		r.between()
	}
	for lineMax := min(st.line, maxLineBytes); ; lineMax = maxLineBytes {
		r.root = read(r.src, newKeyTable(), lineMax)
		if lineMax == maxLineBytes || (r.root.State == st.state && r.root.Sum == st.sum) {
			break
		}
	}
	r.have, r.merged, r.size = true, false, st.size
}

// stamp opens root's file as a read does and passes over its bytes once, through the fixed
// buffer.
func (r *Reader) stamp() stamp {
	f, state, reason := openConf(r.src)
	if f == nil {
		return stamp{state: state, reason: reason}
	}
	st := scan(f, r.buf[:])
	_ = f.Close()
	return st
}

// scan is the pass over the bytes of an opened file. A file that gives more bytes than a read
// takes (it grew after the open's check of its size) is unreadable here as there, and the pass
// ends there.
func scan(f io.Reader, buf []byte) stamp {
	d, st, line := document{sum: fnvOffset}, stamp{state: StateOK}, 0
	for {
		n, err := f.Read(buf)
		st.size += n
		d.hash(buf[:n])
		for _, c := range buf[:n] {
			if line++; c == '\n' {
				st.longest(line)
				line = 0
			}
		}
		switch {
		case st.size > maxFileBytes:
			return stamp{state: StateUnreadable, reason: string(statefile.ReasonOversized)}
		case errors.Is(err, io.EOF):
			st.sum = d.sum
			st.longest(line)
			return st
		case err != nil:
			return stamp{state: StateUnreadable, reason: string(statefile.ReasonIO)}
		}
	}
}

// longest notes a line's length when the dialect takes a line that long.
func (st *stamp) longest(line int) {
	if line <= maxLineBytes+1 && line > st.line {
		st.line = line
	}
}
