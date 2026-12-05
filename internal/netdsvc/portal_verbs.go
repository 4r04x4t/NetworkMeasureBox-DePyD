//go:build !router

package netdsvc

// The portal verbs, the link's HTTP client and the socket's side (portal.go has the check).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/clock"
	"nmb/internal/netd/portal"
)

// call runs one portal verb.
func (p *portalCtl) call(ctx context.Context, r PortalRequest) PortalReply {
	var rep PortalReply
	rep.Offered = p.offered()
	if r.Op != OpPortalStatus && !rep.Offered {
		rep.Error = ErrPortalNotOffered
	} else {
		rep.Error = p.verb(ctx, r, &rep)
	}
	p.fill(&rep)
	return rep
}

func (p *portalCtl) verb(ctx context.Context, r PortalRequest, rep *PortalReply) string {
	p.mu.Lock()
	network := p.link.Network
	p.mu.Unlock()
	switch r.Op {
	case OpPortalPage:
		pg, raw, code := p.fetch(ctx)
		rep.Page, rep.HTML = pg, raw
		return code
	case OpPortalSubmit:
		return p.submit(ctx, r, network)
	case OpPortalAuto, OpPortalForget:
		return p.setLogin(network, r.Op == OpPortalForget, r.On)
	}
	return ""
}

// submit sends the user's own values into the form the user saw; nothing on their behalf.
func (p *portalCtl) submit(ctx context.Context, r PortalRequest, network string) string {
	p.mu.Lock()
	pg := p.page
	p.mu.Unlock()
	if pg == nil {
		return ErrPortalNoPage
	}
	if len(r.Values) > portalValuesMax {
		return ErrPortalForm
	}
	sub, ok := portal.Fill(*pg, r.Form, r.Values)
	if !ok {
		return ErrPortalForm
	}
	code := p.send(ctx, sub)
	p.note(PortalEvent{Network: network, What: "manual_login", Fingerprint: pg.Fingerprint(r.Form), OK: code == ""})
	p.recheck()
	if code != "" || !r.Save || network == "" {
		return code
	}
	keep := portal.Keep(*pg, r.Form, r.Values)
	if keep == nil {
		return ErrPortalPayment
	}
	all, err := p.vault.Load()
	if err != nil {
		return ErrCodeSaveFailed
	}
	all[network] = portal.Login{Network: network, Fingerprint: pg.Fingerprint(r.Form), Values: keep, SavedAt: p.clk.Wall().UnixMilli()}
	if p.vault.Save(all) != nil {
		return ErrCodeSaveFailed
	}
	return ""
}

func (p *portalCtl) setLogin(network string, forget, on bool) string {
	all, err := p.vault.Load()
	if err != nil {
		return ErrCodeSaveFailed
	}
	l, ok := all[network]
	switch {
	case forget:
		delete(all, network)
	case !ok:
		return ErrCodeNotSaved
	default:
		l.Auto = on
		all[network] = l
	}
	if p.vault.Save(all) != nil {
		return ErrCodeSaveFailed
	}
	return ""
}

func (p *portalCtl) fill(rep *PortalReply) {
	p.mu.Lock()
	rep.Check, rep.Network, rep.Uplink = p.last, p.link.Network, p.link.Uplink
	rep.Events = append([]PortalEvent(nil), p.events...)
	name := p.link.Name
	p.mu.Unlock()
	if ifi, err := net.InterfaceByName(name); err == nil && name != "" {
		rep.MAC = ifi.HardwareAddr.String()
	}
	if logins, err := p.vault.Load(); err == nil && rep.Offered {
		l, ok := logins[rep.Network]
		rep.Saved, rep.Auto = ok, ok && l.Auto
	}
}

// linkClient is an HTTP client pinned to the link (SO_BINDTODEVICE), asking the link's own DNS
// servers, with no proxy and no redirect followed.
func linkClient(l portalLink, jar http.CookieJar) portal.Doer {
	bind := func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.BindToDevice(int(fd), l.Name) }); err != nil { // #nosec G115 -- a descriptor
			return err
		}
		return serr
	}
	res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		if len(l.DNS) == 0 {
			return nil, errors.New("portal: the link has no DNS server")
		}
		d := net.Dialer{Control: bind, Timeout: portal.CheckWait}
		return d.DialContext(ctx, network, netip.AddrPortFrom(l.DNS[0], 53).String())
	}}
	d := &net.Dialer{Control: bind, Timeout: portal.CheckWait, Resolver: res}
	tr := &http.Transport{DialContext: d.DialContext, Proxy: nil, MaxIdleConns: 2, IdleConnTimeout: 30 * time.Second,
		TLSHandshakeTimeout: portal.CheckWait, ResponseHeaderTimeout: portal.CheckWait}
	return &http.Client{Transport: tr, Jar: jar, Timeout: portal.CheckWait * 2,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// following is c with up to five redirects followed (the page and the submission only).
func following(d portal.Doer) portal.Doer {
	c, ok := d.(*http.Client)
	if !ok {
		return d
	}
	f := *c
	f.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !portal.WebURL(r.URL) {
			return errors.New("portal: too many redirects")
		}
		return nil
	}
	return &f
}

// portalVerb is the socket's entry for portal.*.
func (s *Server) portalVerb(line []byte) []byte {
	var r PortalRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Portal == nil || d.Decode(&r) != nil || d.More() || !isPortalOp(r.Op) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), portalOpBound)
	defer cancel()
	b, _ := json.Marshal(s.Portal(ctx, r)) // plain types; Values are never answered
	return b
}

func isPortalOp(op string) bool {
	switch op {
	case OpPortalStatus, OpPortalPage, OpPortalSubmit, OpPortalAuto, OpPortalForget:
		return true
	}
	return false
}

// CallPortal sends one portal verb and reads netd's answer (at most portalReplyMax).
func CallPortal(ctx context.Context, dial Dial, clk clock.Clock, r PortalRequest) (PortalReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return PortalReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(portalOpBound + ioBound))
	b, _ := json.Marshal(r) // #nosec G117 -- the user's portal values go to netd's root-only socket, the purpose of the call
	if _, err := c.Write(append(b, '\n')); err != nil {
		return PortalReply{}, err
	}
	var a struct {
		PortalReply
		Refused string `json:"refused"`
	}
	if err := json.NewDecoder(io.LimitReader(c, portalReplyMax)).Decode(&a); err != nil {
		return PortalReply{}, err
	}
	if a.Refused != "" {
		return PortalReply{}, ErrRefused
	}
	return a.PortalReply, nil
}
