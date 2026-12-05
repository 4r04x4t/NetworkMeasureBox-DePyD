// Package peercred names the process at the other end of a control socket (SO_PEERCRED) for
// the services' refusal lines (package LOGFIX item 2): a refused peer is logged with its uid,
// gid, pid and command name, so the owner can tell which program was turned away.
package peercred

import (
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// commMax is the kernel's TASK_COMM_LEN less its NUL.
const commMax = 15

// NoComm stands for a command name that could not be read (the service's ProtectProc=invisible
// hides other users' processes, or the peer has ended): the pid is still there to look up.
const NoComm = "-"

// Peer is the credentials the kernel took at connect time.
type Peer struct {
	UID, GID uint32
	PID      int32
}

// Of reads the peer's credentials; false when the kernel gave none.
func Of(c *net.UnixConn) (Peer, bool) {
	raw, err := c.SyscallConn()
	if err != nil {
		return Peer{}, false
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a descriptor
	}); err != nil || cerr != nil || cred == nil {
		return Peer{}, false
	}
	return Peer{UID: cred.Uid, GID: cred.Gid, PID: cred.Pid}, true
}

// CommFunc gives a pid's command name, or "" when it cannot be read.
type CommFunc func(pid int32) string

// ProcComm reads /proc/<pid>/comm.
func ProcComm(pid int32) string {
	if pid <= 0 {
		return ""
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(int(pid)) + "/comm") // #nosec G304 -- a number under /proc
	if err != nil {
		return ""
	}
	return string(b)
}

// Refusal is the log text of a refused peer: the code, then uid, gid, pid and comm; a peer
// without credentials is "uid=-".
func Refusal(code string, c *net.UnixConn, comm CommFunc) string {
	p, ok := Of(c)
	if !ok {
		return code + " uid=-"
	}
	return Text(code, p, comm)
}

// Text formats a refusal of peer p.
func Text(code string, p Peer, comm CommFunc) string {
	name := ""
	if comm != nil {
		name = cleanComm(comm(p.PID))
	}
	if name == "" {
		name = NoComm
	}
	var b strings.Builder
	b.WriteString(code)
	b.WriteString(" uid=" + strconv.FormatUint(uint64(p.UID), 10))
	b.WriteString(" gid=" + strconv.FormatUint(uint64(p.GID), 10))
	b.WriteString(" pid=" + strconv.FormatInt(int64(p.PID), 10))
	b.WriteString(" comm=" + name)
	return b.String()
}

// cleanComm keeps a command name to its first line, commMax bytes, and the characters
// [A-Za-z0-9._+-]; anything else becomes '_' (a comm is chosen by the peer: no spaces,
// quotes or control characters reach the log line).
func cleanComm(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > commMax {
		s = s[:commMax]
	}
	out := []byte(s)
	for i, c := range out {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '+' || c == '-'
		if !ok {
			out[i] = '_'
		}
	}
	return string(out)
}
