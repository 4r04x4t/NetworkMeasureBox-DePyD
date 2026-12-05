//go:build !router

package cloudflare

import (
	"testing"

	"nmb/internal/speed"
)

// CF-PI (the Pi's row 106, 2026-12-05): the edge never answers the 3rd and 4th download
// connection, and on the two it serves it leaves one request without a first byte: stream 1's
// 9th, stream 2's 19th (136.1 MB = 0.1+1+10+5x25 MB and 361.1 MB = 0.1+1+10+14x25 MB, then
// nothing to the window's end). Cloudflare's ramp reached both inside the window and lost the
// download (stream_loss, 297 MB in 6 s); Python's 100 MB requests reach neither. The line is
// scaled down 75 times for the fake clock, request lengths in proportion.
func TestRow106HeldRequests(t *testing.T) {
	b := newBed(t)
	b.edge.dlCap, b.edge.shrink = 1<<40, 75
	first := 2 + idleSamples
	b.edge.silent = func(conn, req int) bool {
		switch conn - first {
		case 0:
			return req >= 8
		case 1:
			return req >= 18
		}
		return true
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	if res.DownBps == nil || res.Reason != "" {
		t.Fatalf("row 106 shape: reason %q %s", res.Reason, res.RawJSON)
	}
	t.Logf("down %.0f bit/s %s", *res.DownBps, res.RawJSON)
}
