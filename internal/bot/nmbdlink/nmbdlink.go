// Package nmbdlink is the bot's one link to nmbd (package RT-BOT-1, brief D4, 5.3 point 1): it
// asks for the status record over the control socket, the way "nmbd --status" does, and reads
// it. It can call nothing else: nmbd's peer table gives the bot's user the component bot, which
// no other verb names as a caller.
//
// Nothing is trusted that was not checked (as internal/routerd's status client): the run root
// and nmbd's folder are opened as checked handles (owner, mode, no link), the socket must be a
// socket owned by nmbd's user, and before anything is sent the kernel is asked who serves it.
// The record is decoded strictly and judged with this process's own boot stamp: a stale record,
// a record of another boot or from the future is no record.
package nmbdlink

import (
	"context"

	"nmb/internal/bot/watch"
	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// Component is nmbd's component code (F-04c 3.2), whose record is asked for.
const Component = "nmbd"

// runLabel names the run root in statefile's errors (never a path).
const runLabel = "RUN"

// Folder says where nmbd's run folder is and what it must be.
type Folder struct {
	Root     string            // absolute path of the run root
	RootRule statefile.DirRule // what the root must be (root's, 0755)
	Name     string            // nmbd's folder below it
	Rule     statefile.DirRule // what that folder must be; its UID owns and serves the socket
}

// Ask asks nmbd for its record and reads its details. ok is false when there is no fresh
// record of nmbd's: then nothing is concluded.
func Ask(ctx context.Context, clk clock.Clock, f Folder) (watch.Snapshot, bool) {
	root, err := statefile.OpenRoot(runLabel, f.Root, f.RootRule)
	if err != nil {
		return watch.Snapshot{}, false
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Sub(f.Name, f.Rule)
	if err != nil {
		return watch.Snapshot{}, false
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(ctx, clk, ipc.ComponentTarget(dir, f.Rule.UID), []ipc.Spec{{Name: status.VerbGet}})
	if err != nil {
		return watch.Snapshot{}, false
	}
	defer func() { _ = cl.Close() }()
	view := status.Get(ctx, clk, cl, Component)
	if !view.Known {
		return watch.Snapshot{}, false
	}
	return watch.Parse(view.Record.Details)
}
