//go:build !router

package runner

import (
	"errors"
	"net/netip"

	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speedstore"
)

// Measuring per uplink (package G5c; Python's [network] measurement_link and its source-address
// binding): with GeneralOptions.Uplink set, every engine run is bound to the chosen uplink: its
// link is the run's link for the data cap and the counters, the engines' sockets are pinned to
// it (PinDial: SO_BINDTODEVICE), and the row names it (bound_iface, bound_ip). A chosen link
// that is missing or has no address of the server's family is no run (reason link_missing):
// the test never falls back to another link unseen.

// Uplink is the chosen measuring link of one run.
type Uplink struct {
	Link string     // the link's name
	Src4 netip.Addr // its usable IPv4 address (invalid: none)
	Src6 netip.Addr // its usable IPv6 address (invalid: none)
}

// ErrNoUplink is the choice of a link that cannot carry the run.
var ErrNoUplink = errors.New("runner: the measuring uplink is not usable")

// boundRun is the binding of the run in progress.
type boundRun struct {
	link string
	src  netip.Addr
}

// src is the uplink's source address of the family.
func (u Uplink) src(family int) netip.Addr {
	if family == 6 {
		return u.Src6
	}
	return u.Src4
}

// routeOf is the run's link for the family: the chosen uplink when one is wired, else the
// default route's link. It records the binding for runDial and the row.
func (r *Runner) routeOf(family int) (string, error) {
	r.gen.bound = boundRun{}
	if r.o.Uplink == nil {
		return r.o.Links.Route(family)
	}
	if r.o.PinDial == nil {
		return "", ErrNoUplink
	}
	u, err := r.o.Uplink()
	if err != nil {
		return "", err
	}
	src := u.src(family)
	if !netx.ValidLink(u.Link) || !src.IsValid() {
		return "", ErrNoUplink
	}
	r.gen.bound = boundRun{link: u.Link, src: src}
	return u.Link, nil
}

// runDial is the dialer of the run: pinned to the bound uplink, else the unbound one.
func (r *Runner) runDial() speed.DialFunc {
	if r.gen.bound.link == "" {
		return r.o.Dial
	}
	return r.o.PinDial(r.gen.bound.link)
}

// boundColumns names the bound uplink and its source address in the row.
func (r *Runner) boundColumns(row *speedstore.Row) {
	if b := r.gen.bound; b.link != "" {
		row.BoundIface, row.BoundIP = ptr(b.link), ptr(b.src.String())
	}
}
