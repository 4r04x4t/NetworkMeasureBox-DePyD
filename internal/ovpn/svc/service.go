//go:build !router

// Package svc is nmb-ovpn.service (brief N-14): a small controller that keeps the OpenVPN
// server's settings, PKI and client register in its own 0700 folder, writes server.conf from
// typed values only, runs the upstream openvpn program as its child (never a shell, no script
// hook) and talks to it over a unix management socket. nmbd reaches it over its control socket
// (SO_PEERCRED: nmbd and root); nmb-netd alone opens the port and writes the NAT rules.
//
// A client's private key is made here, put into its profile once and never kept (owner Q3).
package svc

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ovpn"
)

// Timing.
const (
	callBound      = 10 * time.Second
	reconcileEvery = 60 * time.Second
	linkWait       = 10 * time.Second
	linkPoll       = 200 * time.Millisecond
)

// Proc is the running openvpn child.
type Proc interface {
	Done() <-chan struct{}
	Stop()
}

// Runner starts openvpn with a config file (a fake in the unit tests).
type Runner interface {
	Start(conf string) (Proc, error)
}

// Kernel sees and marks the tun link (rtnetlink).
type Kernel interface {
	LinkExists(ctx context.Context, name string) (bool, error)
	Adopt(ctx context.Context, name, alias string) error // sets NMB's alias on the link OpenVPN made
}

// Sessions is OpenVPN's management socket.
type Sessions interface {
	Status(ctx context.Context) ([]ovpn.Session, error)
	Kill(ctx context.Context, name string) (bool, error)
}

// Service is the controller; one call at a time (mu).
type Service struct {
	Clock    clock.Clock
	Store    Store
	Bin      string // the openvpn program ("": not installed)
	Runner   Runner
	Kernel   Kernel   // nil: no netlink here
	Mgmt     Sessions // nil: no sessions shown
	MgmtPath string
	User     string    // the service user, management-client-user
	Netd     Netd      // nil: nothing reported (tests)
	Rand     io.Reader // key and serial source
	Logf     func(code string)
	// Forwarder reports whether nmb-adblock serves the clients (nil: never; the list is pushed).
	Forwarder func() bool

	mu        sync.Mutex
	proc      Proc
	failed    string
	fwd       Forwarding
	dnsSource string // what the running config pushes ("": not started)
	restarts  int
}

func (s *Service) log(code string) {
	if s.Logf != nil {
		s.Logf(code)
	}
}

// Run starts the server when enabled, then keeps it running and the CRL fresh until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if s.Store.Settings().Enabled {
		if code := s.Start(ctx); code != "" {
			s.log("ovpn_start_failed " + code)
		}
	}
	t := s.Clock.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Stop(context.Background(), false)
			return
		case <-t.C():
			s.reconcile(ctx)
		}
	}
}

// reconcile restarts a child that ended while the server is on and renews the CRL.
func (s *Service) reconcile(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Store.Settings().Enabled {
		return
	}
	if s.proc != nil && !exited(s.proc) {
		s.renewCRL()
		return
	}
	s.restarts++
	s.log("ovpn_child_ended")
	s.failed = s.start(ctx)
	if s.failed != "" {
		s.log("ovpn_start_failed " + s.failed)
	}
}

func (s *Service) renewCRL() {
	now := s.Clock.Wall()
	if !crlDue(s.Store, now) {
		return
	}
	p, err := ensurePKI(s.Store, s.Rand, now, s.log)
	reg, rerr := s.Store.Register()
	if err != nil || rerr != nil {
		return
	}
	if writeCRL(s.Store, p.CA, s.Rand, now, &reg) == nil {
		_ = s.Store.SaveRegister(reg)
	}
}

func exited(p Proc) bool {
	select {
	case <-p.Done():
		return true
	default:
		return false
	}
}

// Start switches the server on (the setting follows); "" or the error code.
func (s *Service) Start(ctx context.Context) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.Store.Settings()
	if !set.Enabled {
		set.Enabled = true
		if err := s.Store.SaveSettings(set); err != nil {
			return "state_write"
		}
	}
	s.failed = s.start(ctx)
	if s.failed == "" {
		s.log("ovpn_started")
	}
	return s.failed
}

// Stop ends the child and clears netd's rules; keep=false leaves the setting as it is.
func (s *Service) Stop(ctx context.Context, setting bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if setting {
		set := s.Store.Settings()
		set.Enabled = false
		if err := s.Store.SaveSettings(set); err != nil {
			return "state_write"
		}
	}
	s.stop(ctx)
	return ""
}

func (s *Service) stop(ctx context.Context) {
	if s.proc != nil {
		s.proc.Stop()
		<-s.proc.Done()
		s.proc = nil
		s.log("ovpn_stopped")
	}
	s.report(ctx, nil)
}

// ErrNoBin is the reason when the openvpn program is not installed.
var ErrNoBin = errors.New("ovpn: openvpn not installed")
