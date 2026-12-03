//go:build !router

package server

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
)

// The streaming writer (KF-0111, F04e-R03): an answer written in pieces (the live stream now,
// the exports of S-09 later) is never held whole in memory, and a client that takes nothing for
// stallLimit is dropped. The server's own 60-s write timer is lifted for such an answer, and
// each piece gets its own limit on the injected clock instead; when it runs out, the
// connection's write deadline is set into the past, which ends the blocked write at once.

const stallLimit = 60 * time.Second

// NoticeStalled counts a client dropped because it read nothing for 60 s.
const NoticeStalled = "web_client_stalled"

// ErrStalled is the error of a write that the client did not take within 60 s.
var ErrStalled = errors.New("web: the client read nothing for 60 s")

// deadliner is the part of http.ResponseController the writer uses.
type deadliner interface {
	SetWriteDeadline(time.Time) error
	Flush() error
}

// StallWriter writes an answer in pieces; every Write is flushed to the client.
type StallWriter struct {
	clk     clock.Clock
	w       io.Writer
	dl      deadliner
	notice  func(string)
	stalled atomic.Bool
	failed  error
	busy    *atomic.Int64 // writes in progress on the server
	largest *atomic.Int64 // the largest single write on the server (the tests' bound check)
}

// newStallWriter lifts the server's write timer of w's connection; nil when the connection
// cannot take a deadline (then the answer is not streamed).
func newStallWriter(clk clock.Clock, w http.ResponseWriter, notice func(string), busy, largest *atomic.Int64) *StallWriter {
	rc := http.NewResponseController(w)
	if rc.SetWriteDeadline(time.Time{}) != nil {
		return nil
	}
	return &StallWriter{clk: clk, w: w, dl: rc, notice: notice, busy: busy, largest: largest}
}

// Write writes and flushes p; once a write failed, every later one fails too.
func (sw *StallWriter) Write(p []byte) (int, error) {
	if sw.failed != nil {
		return 0, sw.failed
	}
	stop := sw.clk.AfterFunc(stallLimit, func() {
		sw.stalled.Store(true)
		_ = sw.dl.SetWriteDeadline(time.Unix(1, 0))
	})
	sw.busy.Add(1)
	for n := int64(len(p)); n > sw.largest.Load(); {
		if sw.largest.CompareAndSwap(sw.largest.Load(), n) {
			break
		}
	}
	n, err := sw.w.Write(p)
	if err == nil {
		err = sw.dl.Flush()
	}
	sw.busy.Add(-1)
	stop()
	if sw.stalled.Load() {
		sw.notice(NoticeStalled)
		err = ErrStalled
	}
	sw.failed = err
	return n, err
}
