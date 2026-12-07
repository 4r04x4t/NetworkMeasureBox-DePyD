package routerd

import (
	"context"
	"io"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/redact"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// The client behind "nmbd --status [--json]" (package RT-1043b2; brief RT-1043b 3.5, B-R23 to
// B-R25). The owner runs it as root in the ssh session. It writes nothing but its answer: no
// file, no log, no lock.
//
// It trusts nothing it did not check (KF-0267: a privileged program and a folder a weaker user
// writes): the run root and the daemon's folder are opened as checked handles (owner, mode,
// no link), the socket must be a socket owned by the daemon's user, the connection goes by the
// socket's one name through the folder's handle, and before anything is sent the kernel is
// asked who serves it (SO_PEERCRED): any user but the daemon's is refused. The answer is
// decoded strictly, judged with this process's own boot stamp (a stale record, a record of
// another boot, a record from the future are "unknown", never shown as current), and printed
// through the scrubber with every value bounded and every byte outside printable ASCII
// replaced (statusprint.go): a daemon that was taken over cannot write an escape sequence
// into root's terminal.
//
// Bounds (internal/ipc): 1 s to connect, 2 s for the answer.

// Codes of the client's stderr line (the answer itself is on stdout).
const (
	codeStatusUnreachable = "status_unreachable"
	codeOutputFailed      = "output_failed"
	codeMemoryLow         = "memory_low"
)

// StatusDeps is everything the status client uses.
type StatusDeps struct {
	// Clock is the client's clock. nil: the machine's clock on Boot, made behind the proof.
	Clock clock.Clock
	// Boot gives the machine's clock its boot facts; nil: the boot is unknown, and so is
	// every record.
	Boot clock.BootSource
	// Folder is the daemon's run folder as the daemon has it; the owner of its folder is the
	// user that must own and serve the socket.
	Folder Folder
	// Out gets the answer; Stderr one line with a code when the daemon could not be asked.
	Out    io.Writer
	Stderr io.Writer
	// JSON asks for the answer as one JSON object.
	JSON bool
	// Scrubber masks the answer; nil: a scrubber of profile log without needles.
	Scrubber *redact.Scrubber
	// Avail reads the machine's MemAvailable in bytes; nil: no memory check (the PC builds).
	// Below MinAvail, or unreadable, the client asks nothing and ends with the code memory_low
	// (RTFIX1: on the 25 MB router three status clients beside nmbd and a speed test ran the
	// machine out of memory and the kernel killed nmbd).
	Avail    func() (int64, error)
	MinAvail int64
}

// Status is "nmbd --status": it asks the daemon for its status record and prints it. Its first
// statement checks the proof that the seccomp filter is on, as Run does: without it nothing
// is opened and the one line of RefuseStart goes to stderr (brief 3.5; B-R25). It returns
// ExitOK when the record is known and its state is ok, ExitFailure for every other outcome,
// ExitPanic after a panic.
func Status(p sandbox.Proof, d StatusDeps) int {
	if err := p.Check(); err != nil {
		return RefuseStart(d.Clock, d.Stderr, err)
	}
	return statusBody(d)
}

// statusBody is the client behind the proof.
func statusBody(d StatusDeps) (code int) {
	defer func() {
		if recover() != nil {
			panicCode(d.Clock, d.Stderr)
			code = ExitPanic
		}
	}()
	if d.Out == nil {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, "missing dependency")
		return ExitFailure
	}
	if d.Clock == nil {
		d.Clock = clock.New(d.Boot, nil)
	}
	if !d.roomToAsk() {
		refuse(d.Clock, d.Stderr, nil, codeMemoryLow, "")
		return ExitFailure
	}
	view, why := askDaemon(d.Clock, d.Folder)
	// The reader's own stamp is taken with the answer, before the scrubber is built (the slow
	// step): the age that is printed is the record's, not this command's.
	now, nowOK := d.Clock.Boot()
	scrub, err := Deps{Scrubber: d.Scrubber}.scrubber()
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, err.Error())
		return ExitFailure
	}
	if why != "" {
		refuse(d.Clock, d.Stderr, scrub, why, "")
	}
	answer := newShown(view, now, nowOK, scrub).bytes(d.JSON)
	if n, err := d.Out.Write(answer); err != nil || n != len(answer) {
		refuse(d.Clock, d.Stderr, nil, codeOutputFailed, "")
		return ExitFailure
	}
	if view.Known && view.Record.State == status.StateOK {
		return ExitOK
	}
	return ExitFailure
}

// roomToAsk: there is no memory check, or MemAvailable is readable and at least MinAvail.
func (d StatusDeps) roomToAsk() bool {
	if d.Avail == nil {
		return true
	}
	avail, err := d.Avail()
	return err == nil && avail >= d.MinAvail
}

// askDaemon asks the daemon of the folder for its record and judges it. When the daemon could
// not be asked at all the view is unknown with the reason no_answer, and why says in codes
// what stood in the way (never a path or a system text).
func askDaemon(clk clock.Clock, f Folder) (view status.View, why string) {
	unknown := status.View{Reason: status.ReasonNoAnswer}
	dir, err := f.handles()
	if err != nil {
		return unknown, codeRunDirRefused + ": " + refusalDetail(err)
	}
	defer func() { _ = dir.Close() }()
	return askSocket(clk, dir, f.Rule.UID)
}

// askSocket asks the daemon behind the control socket of the checked folder dir. uid is the
// user that must own the socket and serve it: any other is refused before a byte is sent.
func askSocket(clk clock.Clock, dir *statefile.Dir, uid uint32) (view status.View, why string) {
	ctx := context.Background()
	cl, err := ipc.Dial(ctx, clk, ipc.ComponentTarget(dir, uid), []ipc.Spec{{Name: status.VerbGet}})
	if err != nil {
		return status.View{Reason: status.ReasonNoAnswer}, codeStatusUnreachable + ": " + dialCodes(err)
	}
	defer func() { _ = cl.Close() }()
	return status.Get(ctx, clk, cl, Component), ""
}

// dialCodes is the code of a refused dial and, when it has one, its reason code.
func dialCodes(err error) string {
	text := string(ipc.CodeOf(err))
	if text == "" {
		return string(ipc.CodeUnavailable)
	}
	if e, ok := err.(*ipc.Error); ok && e.Reason() != "" {
		text += " " + e.Reason()
	}
	return text
}
