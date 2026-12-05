//go:build !router

package fulld

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime/debug"
	"strconv"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speed/rtr"
	"nmb/internal/statefile/kernrand"
)

// RTR consent from the command line (owner, 2026-12-03; brief M-08 B8 until F-04e has its
// routes): nmbd --rtr-accept reads the terms version and link of RTR's control service (one
// settings call without a client UUID, so RTR registers nothing) and stores the acceptance;
// nmbd --rtr-withdraw deletes the consent, client UUID and loop series. Both write the very
// files the daemon's engine reads at each run (rtrState), so no restart is needed. Root only.

// rtrTermsBound bounds the terms call.
const rtrTermsBound = 30 * time.Second

// RTRConsentDeps are the outside parts of the two commands.
type RTRConsentDeps struct {
	Places Places
	UID    int // the caller's real uid: 0 only
	Dial   speed.DialFunc
	Clock  clock.Clock
	Read   func() (*debug.BuildInfo, bool)
	Engine func(rtr.Deps) (*rtr.Engine, error) // nil: rtr.New with the default service
}

// RTRConsentSystem is RTRConsent on the real machine, as the calling user.
func RTRConsentSystem(withdraw bool, stdout, stderr io.Writer) int {
	return RTRConsent(context.Background(), SystemRTRConsent(realMachine().getuid()), withdraw, stdout, stderr)
}

// SystemRTRConsent is the real machine's deps: the daemon's places, a dial that resolves the
// control host through resolv.conf's name servers.
func SystemRTRConsent(uid int) RTRConsentDeps {
	src := netx.SystemSources()
	return RTRConsentDeps{Places: System(), UID: uid, Dial: resolvingDial(lookup(src)), Clock: clock.New(nil, nil),
		Read: debug.ReadBuildInfo}
}

// resolvingDial dials host:port at the first address the lookup gives (IPv4 first).
func resolvingDial(look func(context.Context, string, string) ([]netip.Addr, error)) speed.DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, err
		}
		for _, fam := range []string{"ip4", "ip6"} {
			addrs, err := look(ctx, fam, host)
			if err == nil && len(addrs) > 0 {
				return netx.Dialer{}.DialDirect(ctx, "tcp", netip.AddrPortFrom(addrs[0], uint16(p)).String()) // #nosec G115 -- 16 bits parsed
			}
		}
		return nil, fmt.Errorf("no address for the control host")
	}
}

// RTRConsent runs --rtr-accept (withdraw false) or --rtr-withdraw; it prints one line.
func RTRConsent(ctx context.Context, d RTRConsentDeps, withdraw bool, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "rtr-consent: refused: %s\n", reason)
		return 1
	}
	switch {
	case d.UID != rootUID:
		return refuse("root only")
	case !d.Places.Known:
		return refuse(d.Places.Reason)
	}
	st := rtrState{o: StateOpener{Open: d.Places.openState, Rule: d.Places.fileRule()}}
	mk := d.Engine
	if mk == nil {
		mk = func(deps rtr.Deps) (*rtr.Engine, error) { return rtr.New(deps, rtr.Config{}) }
	}
	e, err := mk(rtr.Deps{Random: kernrand.Read, Version: Identity(d.Read), State: st})
	if err != nil {
		return refuse("engine_config")
	}
	if withdraw {
		if err := rtr.Withdraw(st, e.ControlURL()); err != nil {
			return refuse("state_write_failed")
		}
		_, _ = fmt.Fprintln(stdout, "rtr-consent: withdrawn")
		return 0
	}
	ctx, cancel := d.Clock.WithTimeout(ctx, rtrTermsBound)
	defer cancel()
	t, err := e.Terms(ctx, speed.Request{Dial: d.Dial, Clock: d.Clock})
	if err != nil {
		return refuse("terms_unreachable")
	}
	if err := rtr.Accept(st, e.ControlURL(), t.Version, t.URL, d.Clock.Wall()); err != nil {
		return refuse("state_write_failed")
	}
	_, _ = fmt.Fprintf(stdout, "rtr-consent: accepted terms version %d (%s) for %s\n", t.Version, t.URL, e.Service().ID)
	return 0
}
