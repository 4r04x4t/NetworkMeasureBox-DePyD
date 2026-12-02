//go:build !router

package server

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"syscall"
)

// The listener (F-04e 4.2; REQ-RM-0034; KF-0061): the configured address and port, and two
// fallbacks so that a wrong setting never locks the owner out. A port below 1024 that the
// process may not bind becomes FallbackPort; an address that cannot be bound becomes all
// addresses. Both are facts of this run: Bound reports them for the log and the status, and
// nothing here can write a setting.

// FallbackPort is the port used when the configured one needs a right the process lacks.
const FallbackPort = 8080

const (
	firstUnprivileged = 1024
	maxPort           = 65535
)

// ListenFunc opens a listening socket (net.Listen in the daemon).
type ListenFunc func(network, address string) (net.Listener, error)

// Bound is an open listener and how it differs from what was asked.
type Bound struct {
	Listener net.Listener
	// Host and Port are what was bound; Host is "" for all addresses.
	Host string
	Port int
	// PortFallback: the configured port needed a right the process lacks.
	// HostFallback: the configured address could not be bound.
	PortFallback, HostFallback bool
}

// Listen binds host:port with the fallbacks. host is an address literal or "" for all
// addresses; a host that is no address literal is never resolved: it counts as unbindable.
func Listen(listen ListenFunc, host string, port int) (Bound, error) {
	if listen == nil || port < 1 || port > maxPort {
		return Bound{}, errors.New("web listen: a listen function and a port of 1..65535 are required")
	}
	b := Bound{Host: host, Port: port}
	if _, err := netip.ParseAddr(host); host != "" && err != nil {
		b.Host, b.HostFallback = "", true
	}
	for {
		ln, err := listen("tcp", net.JoinHostPort(b.Host, strconv.Itoa(b.Port)))
		switch {
		case err == nil:
			b.Listener = ln
			return b, nil
		case errors.Is(err, syscall.EACCES) && b.Port < firstUnprivileged:
			b.Port, b.PortFallback = FallbackPort, true
		case b.Host != "" && unbindable(err):
			b.Host, b.HostFallback = "", true
		default:
			return Bound{}, errors.New("web listen: " + errnoName(err))
		}
	}
}

// unbindable: the address is not one this machine can bind now.
func unbindable(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EINVAL)
}

// errnoName is the error without the address it names (a setting is not echoed into a log).
func errnoName(err error) string {
	var no syscall.Errno
	if errors.As(err, &no) {
		return no.Error()
	}
	return "the socket could not be opened"
}
