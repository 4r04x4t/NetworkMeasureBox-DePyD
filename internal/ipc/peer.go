package ipc

import (
	"errors"
	"net"
	"slices"
	"syscall"
)

// Peer is the other end of a connection: its credentials from SO_PEERCRED (unix(7)) and the
// components its uid hosts.
type Peer struct {
	UID        uint32
	PID        int32
	Components []string
}

// Hosts reports whether the peer's process hosts the component.
func (p Peer) Hosts(comp string) bool { return slices.Contains(p.Components, comp) }

// Resolver maps a uid to the components its process hosts: System.ComponentOf of F-04d 4.9.2
// (P-10's unit list). An error (not_found) means the uid is no NMB component; it may call no
// verb.
type Resolver interface {
	ComponentOf(uid uint32) ([]string, error)
}

// Credentials returns the peer's credentials of a Unix connection (SO_PEERCRED: taken by the
// kernel at connect, not claimed by the peer).
func Credentials(c *net.UnixConn) (syscall.Ucred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return syscall.Ucred{}, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return syscall.Ucred{}, err
	}
	if credErr != nil {
		return syscall.Ucred{}, credErr
	}
	if cred == nil {
		return syscall.Ucred{}, errors.New("no peer credentials")
	}
	return *cred, nil
}
