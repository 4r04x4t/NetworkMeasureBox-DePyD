package figures

import (
	"testing"

	"nmb/internal/ownaction/spans"
	"nmb/internal/probe/outage"
)

// An outage that began behind a captive portal is not the line's (GAPS-6 item 6).
func TestPortalOutageNotCounted(t *testing.T) {
	tb := timeBase{win: spans.Span{Start: 0, End: 10_000_000}}
	o, parts := classifyOutage(outage.Row{StartTS: 1000, EndTS: 600_000, Cause: outage.CausePortal}, 600_000, tb)
	if !o.Own || len(parts) != 0 || o.CountedMs != 0 {
		t.Fatalf("%+v %v", o, parts)
	}
	o, parts = classifyOutage(outage.Row{StartTS: 1000, EndTS: 600_000, Cause: outage.CauseAllLost}, 600_000, tb)
	if o.Own || len(parts) != 1 {
		t.Fatalf("a plain outage counts: %+v", o)
	}
}
