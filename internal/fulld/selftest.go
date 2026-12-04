//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"nmb/internal/clock"
	"nmb/internal/maint"
)

// selftestTimeout bounds the whole self test.
const selftestTimeout = 30 * time.Second

// SelftestSystem is `nmbd --selftest` (package G6); call asks the daemon a verb as root's CLI.
func SelftestSystem(call func(ctx context.Context, verb string, out any) error, stdout io.Writer) int {
	clk := clock.New(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), selftestTimeout)
	defer cancel()
	lines := maint.Selftest(ctx, maint.SelftestDeps{
		Daemon: func(ctx context.Context) error {
			var raw json.RawMessage
			return call(ctx, "status.get", &raw)
		},
		Status: func() (maint.Status, error) { return maint.ReadStatus(maint.StatusFile()) },
		Now:    func() int64 { return clk.Wall().Unix() }})
	return maint.WriteReport(stdout, lines)
}
