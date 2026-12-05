package wire

import (
	"errors"
	"strconv"
)

// The answer bodies of the box routes, byte for byte as the Python server writes them with
// json.dumps (brief S-13 4.5, S13-R1): ", " and ": " as separators, the members in Python's
// order. Nothing of a request ever goes into an answer.

// Added are the counts of a stored upload.
type Added struct {
	Speedtests, PingHours, Events, Diagnostics, Corrected int64
}

// AppendAdded appends the answer of a stored upload.
func AppendAdded(dst []byte, a Added) []byte {
	dst = append(dst, `{"ok": true, "added": {"speedtests": `...)
	dst = strconv.AppendInt(dst, a.Speedtests, 10)
	dst = append(dst, `, "ping_hours": `...)
	dst = strconv.AppendInt(dst, a.PingHours, 10)
	dst = append(dst, `, "events": `...)
	dst = strconv.AppendInt(dst, a.Events, 10)
	dst = append(dst, `, "diagnostics": `...)
	dst = strconv.AppendInt(dst, a.Diagnostics, 10)
	dst = append(dst, `, "corrected": `...)
	dst = strconv.AppendInt(dst, a.Corrected, 10)
	return append(dst, "}}"...)
}

// AppendRefusal appends the answer that refuses a request. The text is one of the fixed list;
// none needs escaping (TestRefusalTextsNeedNoEscape).
func AppendRefusal(dst []byte, r Refusal) []byte {
	dst = append(dst, `{"ok": false, "error": "`...)
	dst = append(dst, r.Text()...)
	return append(dst, `"}`...)
}

// AppendLogsAck appends the answer of a stored logs body (brief S-13 7.1): acked is the last
// seq stored, stored the lines this body added.
func AppendLogsAck(dst []byte, acked, stored int64) []byte {
	dst = append(dst, `{"ok": true, "acked": `...)
	dst = strconv.AppendInt(dst, acked, 10)
	dst = append(dst, `, "stored": `...)
	dst = strconv.AppendInt(dst, stored, 10)
	return append(dst, '}')
}

// AppendRefusalAcked appends a refusal that tells the box where the stored stream ends (sequence
// gap, audit conflict): the box resends from acked + 1, or stops.
func AppendRefusalAcked(dst []byte, r Refusal, acked int64) []byte {
	dst = append(dst, `{"ok": false, "error": "`...)
	dst = append(dst, r.Text()...)
	dst = append(dst, `", "acked": `...)
	dst = strconv.AppendInt(dst, acked, 10)
	return append(dst, '}')
}

// The command kinds a box runs (brief S-13 4.4; REQ-RM-0138) and the engines of "speedtest".
const (
	CmdSpeedtest   = "speedtest"
	CmdDiagnostics = "diagnostics"
	CmdUpload      = "upload"
	MaxServerID    = 9_999_999
)

var commandEngines = []string{"ookla", "rtr", "cloudflare", "fastcom", "all"}

// CommandEngines are the engines a "speedtest" command may name (a copy).
func CommandEngines() []string { return append([]string(nil), commandEngines...) }

// Command is one command handed to a box. Engine and ServerID belong to "speedtest" only;
// ServerID 0 means none.
type Command struct {
	ID       int64
	Kind     string
	Engine   string
	ServerID int64
}

// ErrCommand says a command list is not one the protocol allows; nothing was appended.
var ErrCommand = errors.New("collector wire: command outside the fixed list")

// AppendCommands appends the answer of a poll. A list of more than MaxCommands, a kind or an
// engine outside the fixed lists, or a number outside its range gives ErrCommand and dst as it
// was: the server never sends a box something the protocol does not name.
func AppendCommands(dst []byte, cmds []Command) ([]byte, error) {
	if len(cmds) > MaxCommands {
		return dst, ErrCommand
	}
	out := append(dst, `{"ok": true, "commands": [`...)
	for k := range cmds {
		if !commandOK(&cmds[k]) {
			return dst, ErrCommand
		}
		if k > 0 {
			out = append(out, ", "...)
		}
		out = appendCommand(out, &cmds[k])
	}
	return append(out, "]}"...), nil
}

func commandOK(c *Command) bool {
	if c.ID < 1 || c.ID > maxID {
		return false
	}
	switch c.Kind {
	case CmdDiagnostics, CmdUpload:
		return c.Engine == "" && c.ServerID == 0
	case CmdSpeedtest:
		return codeKnown(commandEngines, []byte(c.Engine)) && c.ServerID >= 0 && c.ServerID <= MaxServerID
	}
	return false
}

func appendCommand(dst []byte, c *Command) []byte {
	dst = append(dst, `{"id": `...)
	dst = strconv.AppendInt(dst, c.ID, 10)
	dst = append(dst, `, "kind": "`...)
	dst = append(dst, c.Kind...)
	dst = append(dst, `", "args": {`...)
	if c.Kind == CmdSpeedtest {
		dst = append(dst, `"engine": "`...)
		dst = append(dst, c.Engine...)
		dst = append(dst, '"')
		if c.ServerID > 0 {
			dst = append(dst, `, "server_id": `...)
			dst = strconv.AppendInt(dst, c.ServerID, 10)
		}
	}
	return append(dst, "}}"...)
}
