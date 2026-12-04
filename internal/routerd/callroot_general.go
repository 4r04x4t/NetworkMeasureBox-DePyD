//go:build !router

package routerd

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/ipc"
)

// CallRoot asks the daemon one verb as root's CLI (the general build's update commands,
// package P-02) and decodes the answer into out.
func CallRoot(ctx context.Context, clk clock.Clock, f Folder, verb string, args, out any) error {
	dir, err := f.handles()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(ctx, clk, ipc.ComponentTarget(dir, f.Rule.UID), []ipc.Spec{{Name: verb}})
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	return cl.Call(ctx, verb, args, out)
}
