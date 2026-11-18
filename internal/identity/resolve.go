package identity

import "io"

// State is what reading one file found.
type State int

// The states of a read.
const (
	Absent     State = iota + 1 // no file at the path
	Unreadable                  // present but not readable by the reading rules
	Present                     // read: Data holds the bytes
)

// Read is the result of reading one box id file. Reason names why a file is unreadable
// (permission, io, symlink, not_regular, links, owner, too_large); never the file's text.
type Read struct {
	State  State
	Data   []byte
	Reason string
}

// Files reads the native and Python files with the reading rules of brief 3.5 and writes the
// native file atomically (F-04c 3.9.1, mode 0644). RootFiles is the implementation on folder
// handles; tests use their own.
type Files interface {
	ReadNative() Read
	ReadPython() Read
	WriteNative(id string) error
}

// Facts are the store's facts at the start (brief 3.5 step 4, 3.8; C01-R07, C01-R09).
type Facts struct {
	Writes          bool // the store's mode is writes (native box or a native-writes state)
	CollectorNative bool // the bridge component collector is native, or the box is a native box
}

// The status values of box_uid (codes.json list box_uid_status) and the event kinds.
const (
	StatusOK          = "ok"
	StatusCreated     = "created"
	StatusMigrated    = "migrated"
	StatusPythonFile  = "python_file"
	StatusPythonSide  = "python_side"
	StatusUnreadable  = "unreadable"
	StatusReplaced    = "replaced"
	StatusWriteFailed = "write_failed"
	StatusWaiting     = "waiting"

	EventCreated    = "box_uid_created"    // info
	EventUnreadable = "box_uid_unreadable" // warn, once per boot
	EventReplaced   = "box_uid_replaced"   // warn, with reason; never the old text
)

// Event is one event the step gives; Reason is set for box_uid_replaced only.
type Event struct {
	Kind, Reason string
}

// Result is the box id in effect ("" = none: the status says why) and the events.
type Result struct {
	ID     string
	Status string
	Events []Event
}

// Resolve runs the order of brief 3.5 at nmbd's start, before any component reads the id:
// 1 the native file, if the native rule accepts it; 2 a native file that cannot be read: no id,
// nothing written; 3 Python's file, if accepted (written to the native path in the mode writes,
// else used from Python's file; never box_uid_created), or unreadable as 2; 4 a new id, only in
// the mode writes and only with a native collector; 5 a readable file outside the native rule
// is replaced under the conditions of 4 with box_uid_replaced. A failed write gives no new id.
func Resolve(files Files, facts Facts, random io.Reader) Result {
	native := files.ReadNative()
	var bad string // the reason of the first readable file outside the rule
	switch native.State {
	case Unreadable:
		return unreadable()
	case Present:
		id := IDText(native.Data)
		if bad = CheckNative(id); bad == "" {
			return Result{ID: id, Status: StatusOK}
		}
	}
	py := files.ReadPython()
	switch py.State {
	case Unreadable:
		return unreadable()
	case Present:
		id := IDText(py.Data)
		reason := CheckNative(id)
		if reason == "" {
			return takePython(files, facts, id, bad)
		}
		if bad == "" {
			bad = reason
		}
	}
	return generate(files, facts, random, bad)
}

func unreadable() Result {
	return Result{Status: StatusUnreadable, Events: []Event{{Kind: EventUnreadable}}}
}

// takePython uses an accepted Python id; in the mode writes it becomes the native file, and a
// native file outside the rule that it replaces is reported.
func takePython(files Files, facts Facts, id, bad string) Result {
	if !facts.Writes {
		return Result{ID: id, Status: StatusPythonFile}
	}
	if err := files.WriteNative(id); err != nil {
		return Result{ID: id, Status: StatusWriteFailed}
	}
	r := Result{ID: id, Status: StatusMigrated}
	if bad != "" {
		r.Events = []Event{{Kind: EventReplaced, Reason: bad}}
	}
	return r
}

// generate is steps 4 and 5.
func generate(files Files, facts Facts, random io.Reader, bad string) Result {
	switch {
	case !facts.CollectorNative:
		return Result{Status: StatusPythonSide} // Python's client makes and sends the id (K2)
	case !facts.Writes:
		return Result{Status: StatusWaiting}
	}
	id, err := Generate(random)
	if err != nil {
		return Result{Status: StatusWriteFailed}
	}
	if err := files.WriteNative(id); err != nil {
		return Result{Status: StatusWriteFailed}
	}
	if bad != "" {
		return Result{ID: id, Status: StatusReplaced, Events: []Event{{Kind: EventReplaced, Reason: bad}}}
	}
	return Result{ID: id, Status: StatusCreated, Events: []Event{{Kind: EventCreated}}}
}
