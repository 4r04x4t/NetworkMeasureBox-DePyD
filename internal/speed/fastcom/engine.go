//go:build !router

// Package fastcom is the Fast.com speed engine of the general build (package M-07, brief
// M-07): the token from the fast.com page script, up to five Open Connect servers from the v2
// API, an HTTP latency per server, then 16 streams each way for 15 s with the first 3 s left
// out, the stable speed, and the loaded latency on a 17th connection. Its own identity only (no
// Origin, Referer or browser agent, no built-in token, D1/D5/D6); a 403 or 429 from any
// Fast.com host stops the run and is handed to the runner's refusal pause (D3, D8). The
// router build does not link it (no crypto/tls there).
package fastcom

import (
	"context"
	"crypto/x509"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
)

// Code is the engine code (F-04b engine list; REQ-CL-0074, REQ-RM-0155).
const Code = "fastcom"

// EngineVersion is the engine's record version (a row's engine_version).
const EngineVersion = "m07.1"

// Protocol constants (brief M-07 3.1, 3.2; Python fastcom.py@ad3758c:41-56).
const (
	pageHost      = "fast.com"
	apiHost       = "api.fast.com"
	apiPath       = "/netflix/speedtest/v2"
	urlCount      = 5
	streamCount   = 16
	downRange     = "/range/0-26214400"
	probeRange    = "/range/0-0"
	upLength      = 10000000
	bufSize       = 64 << 10
	pageMax       = 512 << 10
	scriptMax     = 4 << 20
	apiMax        = 64 << 10
	queryMax      = 1 << 10
	tokenTTL      = 24 * time.Hour
	latencyTimed  = 6
	maxSrvErrors  = 5
	maxDirErrors  = 10
	moveAfter     = 3 // a stream moves to the next server after this many failures in a row
	httpsPort     = 443
	httpPort      = 80
	downMaxPerReq = 26214400 + 1 + bufSize // a range body may not be longer than asked
)

// timing is every span of a run; tests shorten it.
type timing struct {
	window, warmup, sample time.Duration
	probeEvery, probeLimit time.Duration
	connect, head, gap     time.Duration
	retry                  time.Duration
}

func defaultTiming() timing {
	return timing{window: 15 * time.Second, warmup: 3 * time.Second, sample: 500 * time.Millisecond,
		probeEvery: 400 * time.Millisecond, probeLimit: 2 * time.Second, connect: 5 * time.Second,
		head: 3 * time.Second, gap: 50 * time.Millisecond, retry: 200 * time.Millisecond}
}

// Config is the engine's settings.
type Config struct {
	// PlainHTTP asks the API for plain-HTTP servers (https=false; Q-27 measurement); the
	// servers then have no names (F-M07-10: no second API request).
	PlainHTTP bool
}

// Deps are the engine's outside parts.
type Deps struct {
	Random  func([]byte) error // kernel random: seeds the upload payload generator
	Version string             // User-Agent, "NetworkMeasureBox/<version>" or the owner's own
	Roots   *x509.CertPool     // nil = system roots (tests pass a test CA)
	Logf    func(code string)  // codes only, never a token, query, URL or address; nil = none
}

// Engine is the Fast.com engine. It keeps the page token in memory for 24 h (on Mono).
type Engine struct {
	deps   Deps
	cfg    Config
	tm     timing
	peerOK func(netip.Addr) bool

	mu       sync.Mutex
	token    string
	tokenAt  clock.Mono
	tokenClk clock.Clock
}

// New returns the engine.
func New(deps Deps, cfg Config) (*Engine, error) {
	if deps.Random == nil || deps.Version == "" {
		return nil, errors.New("fastcom: Random and Version are required")
	}
	return &Engine{deps: deps, cfg: cfg, tm: defaultTiming(), peerOK: publicAddr}, nil
}

// Code returns "fastcom".
func (e *Engine) Code() string { return Code }

func (e *Engine) log(code string) {
	if e.deps.Logf != nil {
		e.deps.Logf(code)
	}
}

// Run runs one Fast.com test: discovery, latency, download, upload.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Dial == nil || req.Clock == nil {
		return speed.Result{}, errors.New("fastcom: Dial and Clock are required")
	}
	r := newRun(ctx, e, &req)
	defer r.cancel()
	if !req.Budget.Decided {
		return r.finish(speed.ReasonBudgetUndecided), nil
	}
	if !req.Budget.Unlimited && req.Budget.MaxBytes == 0 {
		return r.finish(speed.ReasonDataBudget), nil
	}
	targets, err := r.discover(r.ctx)
	if err != nil {
		return r.finish(reasonOf(err)), nil
	}
	r.latency(r.ctx, targets)
	if r.stopped() {
		return r.finish(r.stopReason()), nil
	}
	ordered := byLatency(targets)
	down, up := r.directions(ordered)
	return r.result(ordered, down, up), nil
}

// directions runs the asked directions in order (download, then upload).
func (r *run) directions(ts []*target) (down, up *dirResult) {
	dir := r.req.Plan.Direction
	if dir == "" || dir == speed.DirectionBidir {
		dir = speed.DirectionBoth
	}
	if dir == speed.DirectionDown || dir == speed.DirectionBoth {
		down = r.transfer(ts, true)
	}
	if r.stopped() {
		return down, up
	}
	if dir == speed.DirectionUp || dir == speed.DirectionBoth {
		up = r.transfer(ts, false)
	}
	return down, up
}

// cachedToken is the token when it is younger than tokenTTL on clk.
func (e *Engine) cachedToken(clk clock.Clock) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.token == "" || e.tokenClk != clk || clk.Mono().Sub(e.tokenAt) >= tokenTTL {
		return "", false
	}
	return e.token, true
}

func (e *Engine) keepToken(clk clock.Clock, tok string) {
	e.mu.Lock()
	e.token, e.tokenAt, e.tokenClk = tok, clk.Mono(), clk
	e.mu.Unlock()
}

func (e *Engine) dropToken() {
	e.mu.Lock()
	e.token, e.tokenClk = "", nil
	e.mu.Unlock()
}

// publicAddr: a global unicast address that is not private, shared (CGNAT), documentation or
// otherwise special (brief M-07 3.1 P3b).
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range specialPrefixes() {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func specialPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2001::/23"),
	}
}
