//go:build !router

package runner

import (
	"context"
	"testing"

	"nmb/internal/speed"
)

// M-08 (brief 4.8; orchestrator 2026-12-03): an engine that did not start because a person's
// gate is closed (RTR's terms not accepted) returns NoRow; the runner stores no row for it,
// the job's summary still says why.
func TestNoRowResultStoresNoRow(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		return speed.Result{Reason: "rtr_terms_not_accepted", NoRow: true}, nil
	})
	v := m.personEngine("librespeed")
	if got := engines(m.rows()); got != "" {
		t.Fatalf("rows %q", got)
	}
	if len(v.Rows) != 1 || v.Rows[0].Stored || v.Rows[0].ReasonCode != "rtr_terms_not_accepted" {
		t.Fatalf("summary %+v", v.Rows)
	}
}
