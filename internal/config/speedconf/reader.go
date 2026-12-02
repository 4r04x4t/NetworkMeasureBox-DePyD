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

// Read is ReadMerged of the two files as they are now. The slices of the answer are shared with
// later answers: they are read, never changed.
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
	return r.out
}

// readRoot parses root's file when it is not the one parsed last. The line buffer of the parse
// is the file's size, not the dialect's 64 KiB: no line of a file is longer than the file. When
// the file changed between the hash and the parse, a line may have been cut by that buffer, so
// the parse is done again as Read does it.
func (r *Reader) readRoot() {
	state, reason, sum, size := r.stamp()
	if r.have && state == r.root.State && reason == r.root.Reason && sum == r.root.Sum {
		return
	}
	if r.between != nil {
		r.between()
	}
	for lineMax := min(size, maxLineBytes); ; lineMax = maxLineBytes {
		r.root = read(r.src, newKeyTable(), lineMax)
		if lineMax == maxLineBytes || (r.root.State == state && r.root.Sum == sum) {
			break
		}
	}
	r.have, r.merged = true, false
}

// stamp opens root's file as a read does and hashes it: the state, reason and sum a parse of
// these bytes gives (Settings.State, Reason, Sum), and the file's size.
func (r *Reader) stamp() (State, string, uint64, int) {
	f, state, reason := openConf(r.src)
	if f == nil {
		return state, reason, 0, 0
	}
	defer func() { _ = f.Close() }()
	d, size := document{sum: fnvOffset}, 0
	for {
		n, err := f.Read(r.buf[:])
		size += n
		d.hash(r.buf[:n])
		switch {
		case size > maxFileBytes:
			return StateUnreadable, string(statefile.ReasonOversized), 0, 0
		case errors.Is(err, io.EOF):
			return StateOK, "", d.sum, size
		case err != nil:
			return StateUnreadable, string(statefile.ReasonIO), 0, 0
		}
	}
}
