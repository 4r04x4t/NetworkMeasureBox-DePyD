package ipc

import (
	"testing"
)

// BenchmarkCallRoundTrip: one small request and its answer over the socket (encode, write, the
// server's read, strict decode, caller check, handler, answer, the client's strict decode).
// Figures for the notes, not a limit.
func BenchmarkCallRoundTrip(b *testing.B) {
	bd := newBedWith(b, nil, []string{"netd"}, echo("status.get", anyComponent()))
	cl := bd.dial()
	args := map[string]string{"component": "netd"}
	b.ReportAllocs()
	for b.Loop() {
		if err := cl.Call(bd.ctx, "status.get", args, nil); err != nil {
			b.Fatal(err)
		}
	}
}
