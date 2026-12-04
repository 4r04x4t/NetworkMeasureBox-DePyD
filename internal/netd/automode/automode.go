// Package automode is the decision of network.mode = auto (package MODE-AUTO; the owner's rule
// of 2026-11-09, nmb/netd/auto_mode.py): standalone behind a router, router mode without one.
//
//   - A DHCP lease from a router on the WAN port, or a router answering a DHCP probe there:
//     standalone (several wired ports: the others are passthrough ports to the WAN port).
//   - No lease, no DHCP answer and no internet on the WAN port for RouterMissing: router mode.
//     It dials PPPoE when a login is saved and a PPPoE server answered (PADO), else it uses USB
//     tethering when present; the LAN and the access point always serve.
//   - One DHCP answer while in router mode: standalone at once. The box never serves DHCP into a
//     segment where another DHCP server answered.
//
// The engine is pure: it holds no socket and reads the time from its caller, so the tests drive
// it with a fake clock.
package automode

import (
	"time"

	"nmb/internal/clock"
)

// Timings (Python ROUTER_MISSING_SEC, PROBE_EVERY_SEC, PPPOE_PROBE_EVERY_SEC).
const (
	// RouterMissing is how long the router must be missing before router mode: a router that
	// reboots does not knock the box out of standalone.
	RouterMissing = 90 * time.Second
	// ProbeEvery is how often the WAN port is asked for a DHCP server while it matters.
	ProbeEvery = 30 * time.Second
	// PPPoEProbeEvery is how often PPPoE discovery runs once a server answered.
	PPPoEProbeEvery = 120 * time.Second
)

// Modes the engine chooses (link.ModeStandalone and link.ModeRouter).
const (
	Standalone = "standalone"
	Router     = "router"
)

// Reasons of a decision (status codes; the page and the bot translate them).
const (
	ReasonLease    = "router_lease"     // a router gave the WAN port an address
	ReasonOffer    = "router_answers"   // a DHCP server answered on the WAN port
	ReasonInternet = "internet_no_dhcp" // internet on the WAN port without a lease (static address)
	ReasonWaiting  = "router_missing"   // no router yet; Wait tells how long until router mode
	ReasonNoCable  = "no_cable"         // router mode: no cable on the WAN port
	ReasonNoRouter = "no_router"        // router mode: no router and no internet
	ReasonPPPoE    = "pppoe_answers"    // router mode: a PPPoE server answered and a login is saved
	ReasonStay     = "still_no_router"  // router mode kept
)

// Uplinks of router mode.
const (
	UplinkNone  = ""
	UplinkPPPoE = "pppoe"
	UplinkUSB   = "usb"
)

// Obs is what the box sees on its WAN side at one moment.
type Obs struct {
	Carrier    bool
	Lease      bool // an IPv4 address from a router and a default route through the WAN port
	Offer      bool // a DHCP server other than the box answered a probe on the WAN port
	Internet   bool // internet from the WAN port's own address
	PADO       bool // a PPPoE server answered discovery on the WAN port
	PPPoELogin bool // a PPPoE user and password are saved
	USB        bool // a USB tethering link is up
	Wired      []string
	WAN        string
}

// Decision is the engine's answer.
type Decision struct {
	Mode        string        `json:"mode"`
	Reason      string        `json:"reason"`
	Wait        time.Duration `json:"-"`                     // ReasonWaiting: time left before router mode
	WaitS       int64         `json:"wait_s,omitempty"`      // Wait in seconds, for the status
	Uplink      string        `json:"uplink,omitempty"`      // router mode: pppoe, usb or none
	Passthrough []string      `json:"passthrough,omitempty"` // standalone: the other wired ports
}

// Engine keeps how long the router has been missing. One goroutine calls it.
type Engine struct {
	missing   bool
	since     clock.Mono
	lastPPPoE bool
}

// Decide chooses the mode for obs; current is the running mode.
func (e *Engine) Decide(now clock.Mono, current string, o Obs) Decision {
	if o.Lease || o.Offer { // a router on the WAN port: never serve into its network
		e.missing = false
		r := ReasonOffer
		if o.Lease {
			r = ReasonLease
		}
		return Decision{Mode: Standalone, Reason: r, Passthrough: others(o.Wired, o.WAN)}
	}
	if !e.missing {
		e.missing, e.since = true, now
	}
	pppoe := o.PADO && o.PPPoELogin
	switch {
	case pppoe && current != Router:
		// A home router never answers PPPoE discovery: the cable is on the ISP's ONT or modem.
		return e.router(ReasonPPPoE, o, true)
	case current == Router:
		return e.router(ReasonStay, o, pppoe || e.lastPPPoE)
	case o.Internet:
		e.missing = false
		return Decision{Mode: Standalone, Reason: ReasonInternet}
	}
	if left := RouterMissing - now.Sub(e.since); left > 0 {
		return Decision{Mode: current, Reason: ReasonWaiting, Wait: left, WaitS: int64((left + time.Second - 1) / time.Second)}
	}
	r := ReasonNoRouter
	if !o.Carrier {
		r = ReasonNoCable
	}
	return e.router(r, o, pppoe)
}

func (e *Engine) router(reason string, o Obs, pppoe bool) Decision {
	e.lastPPPoE = pppoe
	d := Decision{Mode: Router, Reason: reason}
	switch {
	case pppoe:
		d.Uplink = UplinkPPPoE
	case o.USB:
		d.Uplink = UplinkUSB
	}
	return d
}

func others(wired []string, wan string) []string {
	var out []string
	for _, p := range wired {
		if p != wan {
			out = append(out, p)
		}
	}
	return out
}

// ProbeDue tells whether the WAN port is asked for a DHCP server now: at once after a cable
// goes in, else every ProbeEvery. Without a cable or with a lease nobody is asked.
func ProbeDue(now, last clock.Mono, never, pluggedIn, carrier, lease bool) bool {
	return carrier && !lease && (never || pluggedIn || now.Sub(last) >= ProbeEvery)
}

// PPPoEDue tells whether PPPoE discovery runs now: only with a login, a cable and no router;
// every ProbeEvery until a server answered, then every PPPoEProbeEvery.
func PPPoEDue(now, last clock.Mono, never, pluggedIn, answered bool, o Obs) bool {
	if !o.PPPoELogin || !o.Carrier || o.Lease || o.Offer {
		return false
	}
	every := ProbeEvery
	if answered {
		every = PPPoEProbeEvery
	}
	return never || pluggedIn || now.Sub(last) >= every
}
