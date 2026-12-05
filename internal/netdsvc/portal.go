//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/portal"
	"nmb/internal/netd/portalstate"
)

// The captive portal verbs of the guest receiver's Wi-Fi link (package GAPS-6 item 6, roadmap
// 6B.6). The check runs by itself and marks the link "behind a captive portal" (PortalFile: the
// speed runner skips its tests and the outage detector books no outage of the line while the
// link carries the uplink). The relay (portal.page, portal.submit) and the saved login with its
// automatic re-login are NOT OFFERED until the owner has tested them on a real portal: they
// answer not_offered unless the trial file exists (docs/TESTING.md).
const (
	OpPortalStatus = "portal.status"
	OpPortalPage   = "portal.page"   // fetch the portal page over the link, for the sandboxed frame
	OpPortalSubmit = "portal.submit" // send the user's values into the page's form, once
	OpPortalAuto   = "portal.auto"   // switch the automatic re-login of this network on or off
	OpPortalForget = "portal.forget" // delete the saved login of this network
	// PortalFile is the published state (read by nmbd); PortalTrialFile offers the relay.
	PortalFile      = portalstate.File
	PortalTrialFile = "/var/lib/nmb-netd/portal-trial"
	portalKeyFile   = "/var/lib/nmb-netd/portal.key"
	portalLogins    = "/var/lib/nmb-netd/portal-logins"
	// Refusal codes of the portal verbs.
	ErrPortalNotOffered = "not_offered"
	ErrPortalNoLink     = "no_link"
	ErrPortalNoPage     = "no_page"
	ErrPortalForm       = "bad_form"
	ErrPortalFetch      = "fetch_failed"
	ErrPortalPayment    = "payment_not_saved"
	// Timing: the check while open and while held, the pace of an automatic login and the
	// least time between two of them on one network.
	portalOpenEvery = 60 * time.Second
	portalHeldEvery = 15 * time.Second
	portalAutoPace  = 3 * time.Second
	portalAutoGap   = 10 * time.Minute
	portalOpBound   = 45 * time.Second
	portalEventsMax = 20
	portalValuesMax = 16
	portalHTMLMax   = 256 << 10
	portalReplyMax  = 1 << 20
)

// PortalRequest is one portal verb.
type PortalRequest struct {
	Op     string            `json:"op"`
	Form   int               `json:"form,omitempty"`
	Values map[string]string `json:"values,omitempty"` // portal.submit only; never logged or answered
	Save   bool              `json:"save,omitempty"`
	On     bool              `json:"on,omitempty"` // portal.auto
}

// PortalEvent is one line of the portal's history (shown in the Web UI and the bot).
type PortalEvent struct {
	At          int64  `json:"ts"`
	Network     string `json:"network,omitempty"`
	What        string `json:"what"` // detected, passed, expired, auto_login, auto_refused, manual_login
	Fingerprint string `json:"fingerprint,omitempty"`
	OK          bool   `json:"ok,omitempty"`
	Reason      string `json:"reason,omitempty"`
	TookS       int64  `json:"took_s,omitempty"`
}

// PortalReply is the portal's state, and the page for portal.page.
type PortalReply struct {
	Offered bool           `json:"offered"`
	Check   *portal.Result `json:"check,omitempty"`
	Network string         `json:"network,omitempty"`
	MAC     string         `json:"mac,omitempty"` // the box's address on the link, for the portal's staff
	Uplink  bool           `json:"holds_uplink"`
	Saved   bool           `json:"saved_login"`
	Auto    bool           `json:"auto"`
	Events  []PortalEvent  `json:"events,omitempty"`
	Page    *portal.Page   `json:"page,omitempty"`
	HTML    []byte         `json:"html,omitempty"` // portal.page: the raw page for the sandboxed frame
	Error   string         `json:"error,omitempty"`
}

// portalLink is what the receiver tells the portal about its link.
type portalLink struct {
	Name    string
	Network string
	DNS     []netip.Addr
	API     string // DHCP option 114
	Uplink  bool   // no wired link: this link carries the uplink
}

type portalCtl struct {
	clk       clock.Clock
	logf      func(string)
	vault     portal.Vault
	trialFile string
	pubFile   string
	client    func(l portalLink, jar http.CookieJar) portal.Doer
	pace      time.Duration // the wait before an automatic login

	mu       sync.Mutex
	link     portalLink
	last     *portal.Result
	next     clock.Mono
	heldAt   clock.Mono
	jar      http.CookieJar
	page     *portal.Page
	autoAt   map[string]clock.Mono
	events   []PortalEvent
	checking sync.Mutex
}

func newPortal(clk clock.Clock, logf func(string)) *portalCtl {
	return &portalCtl{clk: clk, logf: logf, vault: portal.Vault{KeyFile: portalKeyFile, File: portalLogins},
		trialFile: PortalTrialFile, pubFile: PortalFile, client: linkClient, pace: portalAutoPace, autoAt: map[string]clock.Mono{}}
}

// follow is called by the receiver's loop with its link ("" Name: down); it checks when due.
func (p *portalCtl) follow(ctx context.Context, l portalLink) {
	p.mu.Lock()
	now := p.clk.Mono()
	changed := l.Name != p.link.Name || l.Network != p.link.Network
	if changed {
		p.link, p.last, p.page, p.next = l, nil, nil, now
		p.jar, _ = cookiejar.New(nil)
	}
	p.link.Uplink, p.link.DNS, p.link.API = l.Uplink, l.DNS, l.API
	due := l.Name != "" && !now.Before(p.next)
	p.mu.Unlock()
	if changed {
		p.publish()
	}
	if due {
		p.check(ctx)
	}
}

// check runs one check and acts on the change: a new portal is logged (and, on a network whose
// automatic login is on, met by it), a passed one is logged with the time it took.
func (p *portalCtl) check(ctx context.Context) {
	if !p.checking.TryLock() {
		return
	}
	defer p.checking.Unlock()
	p.mu.Lock()
	l, jar, prev := p.link, p.jar, p.last
	p.mu.Unlock()
	if l.Name == "" {
		return
	}
	cctx, cancel := p.clk.WithTimeout(ctx, portal.CheckWait)
	r := portal.Check(cctx, p.client(l, jar), l.API, p.clk.Wall())
	cancel()
	r.Link = l.Name
	p.mu.Lock()
	now := p.clk.Mono()
	was := ""
	if prev != nil {
		was = prev.State
	}
	p.last = &r
	p.next = now.Add(portalOpenEvery)
	switch {
	case r.State == portal.StatePortal && was != portal.StatePortal:
		p.heldAt = now
		what := "detected"
		if was == portal.StateOpen {
			what = "expired" // the session ran out: not an outage of the line
		}
		p.eventLocked(PortalEvent{Network: l.Network, What: what})
	case r.State == portal.StateOpen && was == portal.StatePortal:
		p.eventLocked(PortalEvent{Network: l.Network, What: "passed", OK: true, TookS: int64(now.Sub(p.heldAt) / time.Second)})
	}
	if r.State == portal.StatePortal {
		p.next = now.Add(portalHeldEvery)
	}
	p.mu.Unlock()
	p.publish()
	if r.State == portal.StatePortal && was != portal.StatePortal {
		p.autoLogin(ctx, l)
	}
}

func (p *portalCtl) eventLocked(e PortalEvent) {
	e.At = p.clk.Wall().UnixMilli()
	p.events = append(p.events, e)
	if len(p.events) > portalEventsMax {
		p.events = p.events[len(p.events)-portalEventsMax:]
	}
	msg := "portal_" + e.What + " network_len=" + strconv.Itoa(len(e.Network))
	if e.Fingerprint != "" {
		msg += " terms=" + e.Fingerprint[:12]
	}
	if e.Reason != "" {
		msg += " reason=" + e.Reason
	}
	if e.What == "auto_login" || e.What == "manual_login" {
		msg += " ok=" + map[bool]string{true: "1", false: "0"}[e.OK]
	}
	p.logf(msg)
}

// publish writes PortalFile: {link, state, holds_uplink}; nothing else (no network name).
func (p *portalCtl) publish() {
	p.mu.Lock()
	v := struct {
		Link   string `json:"link,omitempty"`
		State  string `json:"state,omitempty"`
		Uplink bool   `json:"holds_uplink"`
	}{Link: p.link.Name, Uplink: p.link.Uplink}
	if p.last != nil {
		v.State = p.last.State
	}
	p.mu.Unlock()
	if p.pubFile == "" {
		return
	}
	b, _ := json.Marshal(v)
	tmp := p.pubFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil && os.Chmod(tmp, 0o644) == nil { // #nosec G302 G306 -- nmbd reads it (the unit's UMask would hide it); no secret
		_ = os.Rename(tmp, p.pubFile)
	}
}

func (p *portalCtl) offered() bool {
	_, err := os.Lstat(p.trialFile)
	return err == nil
}

// autoLogin meets a portal with the saved login when the user switched it on for the network.
func (p *portalCtl) autoLogin(ctx context.Context, l portalLink) {
	if !p.offered() || l.Network == "" {
		return
	}
	logins, err := p.vault.Load()
	lg, ok := logins[l.Network]
	if err != nil || !ok || !lg.Auto {
		return
	}
	p.mu.Lock()
	last, seen := p.autoAt[l.Network]
	now := p.clk.Mono()
	if seen && now.Sub(last) < portalAutoGap {
		p.mu.Unlock()
		return
	}
	p.autoAt[l.Network] = now
	p.mu.Unlock()
	pg, _, code := p.fetch(ctx)
	if code != "" {
		p.note(PortalEvent{Network: l.Network, What: "auto_refused", Reason: code})
		return
	}
	sub, why := portal.Auto(*pg, &lg)
	if why != "" {
		p.note(PortalEvent{Network: l.Network, What: "auto_refused", Reason: why})
		return
	}
	if p.clk.Sleep(ctx, p.pace) != nil { // a human pace: never at once
		return
	}
	ok = p.send(ctx, sub) == ""
	p.note(PortalEvent{Network: l.Network, What: "auto_login", Fingerprint: lg.Fingerprint, OK: ok})
	p.recheck()
}

func (p *portalCtl) note(e PortalEvent) {
	p.mu.Lock()
	p.eventLocked(e)
	p.mu.Unlock()
}

// recheck makes the next follow check at once.
func (p *portalCtl) recheck() {
	p.mu.Lock()
	p.next = p.clk.Mono()
	p.mu.Unlock()
}

// fetch reads the portal page over the link with the link's cookies (the portal sees the box).
func (p *portalCtl) fetch(ctx context.Context) (*portal.Page, []byte, string) {
	p.mu.Lock()
	l, jar, r := p.link, p.jar, p.last
	p.mu.Unlock()
	if l.Name == "" {
		return nil, nil, ErrPortalNoLink
	}
	target := portal.CheckURL
	if r != nil && r.URL != "" {
		target = r.URL
	}
	u, err := url.Parse(target)
	if err != nil || !portal.WebURL(u) {
		return nil, nil, ErrPortalFetch
	}
	cctx, cancel := p.clk.WithTimeout(ctx, portal.CheckWait*2)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, ErrPortalFetch
	}
	resp, err := following(p.client(l, jar)).Do(req)
	if err != nil {
		return nil, nil, ErrPortalFetch
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, portalHTMLMax))
	pg := portal.Parse(bytes.NewReader(raw), resp.Request.URL)
	p.mu.Lock()
	p.page = &pg
	p.mu.Unlock()
	return &pg, raw, ""
}

// send submits one form over the link (redirects followed, at most five).
func (p *portalCtl) send(ctx context.Context, s portal.Submission) string {
	p.mu.Lock()
	l, jar := p.link, p.jar
	p.mu.Unlock()
	cctx, cancel := p.clk.WithTimeout(ctx, portal.CheckWait*2)
	defer cancel()
	var req *http.Request
	var err error
	if s.Method == http.MethodPost {
		req, err = http.NewRequestWithContext(cctx, http.MethodPost, s.Action, strings.NewReader(s.Values.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		u, perr := url.Parse(s.Action)
		if perr != nil {
			return ErrPortalForm
		}
		u.RawQuery = s.Values.Encode()
		req, err = http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	}
	if err != nil {
		return ErrPortalForm
	}
	resp, err := following(p.client(l, jar)).Do(req)
	if err != nil {
		return ErrPortalFetch
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, portalHTMLMax))
	_ = resp.Body.Close()
	return ""
}
