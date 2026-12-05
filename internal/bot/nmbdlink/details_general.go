//go:build !router

package nmbdlink

import (
	"context"
	"encoding/json"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// maxDetails bounds the record's details the general build's bot reads raw (package ALERTS).
const maxDetails = 64 << 10

// AskDetails is Ask's record as its raw details object, for the general build's loss and
// latency alerts (internal/bot/general); checked the same way, at most maxDetails bytes.
func AskDetails(ctx context.Context, clk clock.Clock, f Folder) ([]byte, bool) {
	root, err := statefile.OpenRoot(runLabel, f.Root, f.RootRule)
	if err != nil {
		return nil, false
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Sub(f.Name, f.Rule)
	if err != nil {
		return nil, false
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(ctx, clk, ipc.ComponentTarget(dir, f.Rule.UID), []ipc.Spec{{Name: status.VerbGet}})
	if err != nil {
		return nil, false
	}
	defer func() { _ = cl.Close() }()
	view := status.Get(ctx, clk, cl, Component)
	raw := json.RawMessage(view.Record.Details)
	if !view.Known || len(raw) == 0 || len(raw) > maxDetails {
		return nil, false
	}
	return raw, true
}
