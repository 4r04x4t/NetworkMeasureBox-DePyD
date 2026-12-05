package pppoe

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Session is the data side of a session (the kernel's channel and pppN unit).
type Session interface {
	Chan
	Name() string
	Close()
}

// Host applies an up session: the address, the default route through the pppN link, its MTU
// and its state. Down takes them away; a link already gone is fine.
type Host interface {
	Up(ctx context.Context, link string, u Up) error
	Down(ctx context.Context, link string, u Up)
}

// Status is what the page and the log show: never the user nor the password.
type Status struct {
	State string       `json:"state"` // discovery, negotiating, up, waiting, stopped
	Code  string       `json:"code,omitempty"`
	Link  string       `json:"link,omitempty"`
	Local netip.Addr   `json:"local,omitzero"`
	Peer  netip.Addr   `json:"peer,omitzero"`
	DNS   []netip.Addr `json:"dns,omitempty"`
	Ups   int          `json:"ups"`
}

// Client keeps the WAN's PPPoE session up until its context ends.
type Client struct {
	Link     string
	User     string
	Password []byte
	Service  string
	Clock    clock.Clock
	Disc     func(link string) (DiscConn, error)
	Open     func(link string, p Peer, mru int) (Session, error)
	Host     Host
	Logf     func(code string)

	mu sync.Mutex
	st Status
}

// retry waits after a failed session: doubling from 5 s to 1 min.
const (
	retryFirst = 5 * time.Second
	retryMax   = time.Minute
)

// Run runs sessions until ctx ends.
func (c *Client) Run(ctx context.Context) {
	wait := retryFirst
	for ctx.Err() == nil {
		up, err := c.once(ctx)
		if ctx.Err() != nil {
			break
		}
		if up {
			wait = retryFirst
		}
		c.set(Status{State: "waiting", Code: code(err)})
		c.log("pppoe_" + code(err))
		if c.Clock.Sleep(ctx, wait) != nil {
			break
		}
		wait = min(wait*2, retryMax)
	}
	c.set(Status{State: "stopped"})
}

func code(err error) string {
	if err == nil {
		return "down"
	}
	return err.Error()
}

// once is one session: discovery, the kernel's session, negotiation, then up until it ends.
func (c *Client) once(ctx context.Context) (bool, error) {
	c.set(Status{State: "discovery"})
	d, err := c.Disc(c.Link)
	if err != nil {
		return false, errors.New("discovery_socket")
	}
	defer func() { _ = d.Close() }()
	peer, err := discover(ctx, d, c.Clock, c.Service)
	if err != nil {
		return false, err
	}
	defer padt(d, peer)
	s, err := c.Open(c.Link, peer, maxMRU)
	if err != nil {
		c.log("pppoe_kernel_failed")
		return false, errors.New("kernel_session")
	}
	defer s.Close()
	c.set(Status{State: "negotiating", Link: s.Name()})
	l := newLink(s, c.Clock, c.User, c.Password)
	up, err := l.negotiate(ctx)
	if err != nil {
		return false, err
	}
	if err := c.Host.Up(ctx, s.Name(), up); err != nil {
		c.Host.Down(context.WithoutCancel(ctx), s.Name(), up)
		return false, errors.New("apply_failed")
	}
	defer c.Host.Down(context.WithoutCancel(ctx), s.Name(), up)
	c.up(s.Name(), up)
	c.log("pppoe_up")
	return true, l.keep(ctx)
}

func (c *Client) up(link string, u Up) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.st = Status{State: "up", Link: link, Local: u.Local, Peer: u.Peer, DNS: u.DNS, Ups: c.st.Ups + 1}
}

func (c *Client) set(s Status) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s.Ups = c.st.Ups
	c.st = s
}

// Status is the session's state now.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st
}

func (c *Client) log(code string) {
	if c.Logf != nil {
		c.Logf(code)
	}
}
