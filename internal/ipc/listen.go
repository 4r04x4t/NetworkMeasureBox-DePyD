package ipc

import (
	"errors"
	"net"
	"syscall"

	"nmb/internal/statefile"
)

// SocketName is the name of every component's control socket (F-04c 3.10.1:
// RUN/<comp>/ctl.sock).
const SocketName = "ctl.sock"

// SocketMode is its mode: the owner and the allowed client group may connect.
const SocketMode = 0o660

// Listener is a component's listening socket in its own RUN folder.
type Listener struct {
	*net.UnixListener
	entry statefile.Entry
}

// Listen makes the socket name in the component's own folder (a checked descriptor of
// RUN/<comp>) with mode 0660 and the allowed client group (statefile's ListenUnix: bound under a
// temporary name, mode and group set and checked, renamed into place). gid is the client group,
// or statefile.AnyGroup to keep the folder's.
func Listen(dir *statefile.Dir, name string, gid int64) (*Listener, error) {
	ln, e, err := dir.ListenUnix(name, SocketMode, gid)
	if err != nil {
		return nil, err
	}
	return &Listener{UnixListener: ln, entry: e}, nil
}

// Entry is what lstat told about the socket when it was made (its mode, group and inode).
func (l *Listener) Entry() statefile.Entry { return l.entry }

// Close stops listening. The socket's name stays: Linux cannot remove a name only if it is still
// this socket's, and a later instance may have renamed its own socket over it (review round 1:
// a check, then a removal by name, could remove the new one). A client of the stale name gets
// "connection refused" (unavailable, as for a missing socket), and the next start's Listen
// replaces it in one step.
func (l *Listener) Close() error { return l.UnixListener.Close() }

// activatedBacklog is the listen queue Activated sets: the server admits 32 connections at most.
const activatedBacklog = 64

// Activated readies a listening socket that the init system made and handed over (socket
// activation: RUN/db-bridge/ctl.sock, root:<bridge client group> 0660 from a systemd socket unit,
// served by the bridge writer; F-04c 3.9.3, F-04d 4.9.2). The kernel gives a client, as
// SO_PEERCRED, the credentials of the process that called listen(2), not of the one that accepts:
// without this a client would see the init system (uid 0) and refuse the bridge writer, or accept
// any process the socket was handed to. Activated checks that ln is a listening Unix stream
// socket and calls listen(2) on it again, so clients see this process from then on (review
// round 2). A connection queued before the call carries the init system's credentials and is
// refused by its client (peer_mismatch), which connects again. Call it before Serve.
func Activated(ln *net.UnixListener) error {
	rc, err := ln.SyscallConn()
	if err != nil {
		return err
	}
	var lerr error
	if err := rc.Control(func(fd uintptr) { lerr = relisten(int(fd)) }); err != nil {
		return err
	}
	return lerr
}

// relisten checks the socket and listens on it again from this process.
func relisten(fd int) error {
	typ, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	if err != nil {
		return err
	}
	listening, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	if err != nil {
		return err
	}
	if typ != syscall.SOCK_STREAM || listening != 1 {
		return errors.New("ipc: an activated socket must be a listening Unix stream socket")
	}
	return syscall.Listen(fd, activatedBacklog)
}
