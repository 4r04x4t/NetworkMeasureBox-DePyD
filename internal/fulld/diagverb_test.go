//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nmb/internal/ipc"
	fakeclock "nmb/internal/testbed/clock"
)

// GAPS-4: diag.markdown makes the diagnostics area's text and report.part gives it once; without
// the area, or with an area that has no scrubber, nothing is made.
func TestDiagVerb(t *testing.T) {
	clk := fakeclock.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	for _, md := range []*diagLive{nil, {}, {make: func(context.Context) (string, bool) { return "x", false }}} {
		if _, err := (&History{clk: clk, md: md}).makeDiag(ctx, nil); err == nil {
			t.Fatalf("made without a scrubbed text (%v)", md)
		}
	}
	md := &diagLive{}
	md.set(func(context.Context) (string, bool) { return "# masked", true })
	h := &History{clk: clk, md: md}
	a, err := h.makeDiag(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := a.(ReportMade)
	if m.Name != "nmb-diagnostics.md" || m.Size != len("# masked") || len(m.Token) != 32 {
		t.Fatalf("%+v", m)
	}
	raw, _ := json.Marshal(partArgs{Token: m.Token})
	p, err := h.reportPart(ctx, &ipc.Request{Args: raw})
	if err != nil || string(p.(ReportPart).Data) != "# masked" || !p.(ReportPart).Last {
		t.Fatalf("part %+v %v", p, err)
	}
	if _, err := h.reportPart(ctx, &ipc.Request{Args: raw}); err == nil {
		t.Fatal("read twice")
	}
}

// LLMB: diag.llm without a builder makes nothing; a made one is kept under the summary's name.
func TestLLMVerb(t *testing.T) {
	clk := fakeclock.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)
	for _, l := range []*llmLive{nil, {}} {
		if _, err := (&History{clk: clk, llm: l}).makeLLM(context.Background(), nil); err == nil {
			t.Fatal("made without a builder")
		}
	}
}
