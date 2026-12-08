//go:build router

package runner

import (
	"testing"

	"nmb/internal/speed"
	"nmb/internal/speedstore"
)

// RTDONE: the router's LibreSpeed row keeps the ping and jitter of the engine's record (row 100
// had ping_us 16398 only in raw_json); a negative or missing figure stays NULL.
func TestRouterRowKeepsLibreSpeedPing(t *testing.T) {
	var r Runner
	var row speedstore.Row
	r.rowExtras(&row, speed.Result{RawJSON: []byte(`{"engine":"librespeed","ping_us":16398,"jitter_us":550}`)}, nil)
	if row.PingUs == nil || *row.PingUs != 16398 || row.JitterUs == nil || *row.JitterUs != 550 {
		t.Fatalf("ping %v jitter %v", row.PingUs, row.JitterUs)
	}
	var none speedstore.Row
	r.rowExtras(&none, speed.Result{RawJSON: []byte(`{"ping_us":-1}`)}, nil)
	r.rowExtras(&none, speed.Result{RawJSON: []byte(`not json`)}, nil)
	if none.PingUs != nil || none.JitterUs != nil {
		t.Fatalf("ping %v jitter %v", none.PingUs, none.JitterUs)
	}
}
