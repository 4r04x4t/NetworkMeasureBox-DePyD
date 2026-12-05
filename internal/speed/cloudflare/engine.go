//go:build !router

// Package cloudflare is the Cloudflare speed engine (package M-06, brief docs/briefs/M-06.md):
// 4 parallel fixed-time HTTP/1.1 TLS streams per direction to the Cloudflare edge that the
// line's routing reaches for speed.cloudflare.com, 2 s warm-up and a 6 s window, idle and loaded
// latency from TCP handshakes. Everything in-process (crypto/tls, plainhttp); no server list,
// no browser identity, nothing sent to Cloudflare beyond the test itself (M06-R8, M06-R12).
// The router build links no crypto/tls, so the package is general-build only.
package cloudflare

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"nmb/internal/speed"
)

// Code is the engine code (F-04b engine list); EngineVersion the version of its method spec
// (brief 4.6, B11: an in-process engine has no binary version).
const (
	Code          = "cloudflare"
	EngineVersion = "cloudflare-method/1"
	// DefaultHost is the only host the engine talks to (REQ-RM-1112: no address, colo or country).
	DefaultHost = "speed.cloudflare.com"
)

// The page the service's own test runs on, sent as Python's engine did (nmb/speed/cloudflare.py
// _cf_headers): without them the edge answers __down with HTTP 429 (live, 2026-12-05). Owner
// decision 2026-12-05 (options A and C): this engine only; it supersedes M06-R8 / D2 here.
const (
	referer = "https://speed.cloudflare.com/"
	origin  = "https://speed.cloudflare.com"
)

// Method constants (brief 4.2).
const (
	streams          = 4
	phaseLen         = 8 * time.Second
	warmup           = 2 * time.Second
	minWindow        = 5 * time.Second
	idleSamples      = 20
	idleInterval     = 80 * time.Millisecond
	probeInterval    = 500 * time.Millisecond
	downRequest      = 100_000_000      // Python's REQUEST_BYTES (CF-PI, 2026-12-05)
	upRequest        = 25_000_000       // Python's UPLOAD_REQUEST_BYTES
	stallTimeout     = 15 * time.Second // owner, 2026-12-05 (option C): the edge's first byte can take 3-18 s
	connectTimeout   = 5 * time.Second
	headTimeout      = 15 * time.Second // as stallTimeout
	reconnectPause   = 200 * time.Millisecond
	reconnectsPerStr = 2
	runDeadline      = 60 * time.Second
	minCoverPermille = 950 // a stream must cover 95 % of its window
	impossiblePerMil = 1050
	bufSize          = 64 << 10
	port             = 443
)

// Deps are the engine's outside parts.
type Deps struct {
	// Random fills the run's 32-byte upload seed (kernel random). Required.
	Random func([]byte) error
	// UserAgent is C-05's agent for component "cloudflare"; Custom says it is the owner's value.
	UserAgent string
	Custom    bool
	// Resolve looks the host up through the measured link's resolver; nil: the system resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Roots are the CA roots; nil: the system's, found at run time.
	Roots RootPool
	// Grade is R-01's bufferbloat grade; nil: no grade (NULL).
	Grade func(idleMs, downLoadedMs, upLoadedMs *float64) (grade *string, deltaMs *float64)
	// Logf gets event codes with one class word, never an address; nil: none.
	Logf func(event, class string)
	// Host replaces DefaultHost (tests only use a test name).
	Host string
	// TCPInfo reads a socket's counters; nil: the kernel's TCP_INFO.
	TCPInfo func(any) (TCPInfo, bool)
	// OutQ reads a socket's unsent-or-unacknowledged byte count (SIOCOUTQ); nil: the kernel's.
	OutQ func(any) (uint64, bool)
	// RmemMax is the kernel's largest TCP receive buffer (tcp_rmem max) for EstimateBytes; nil
	// or false: 6 MiB, the kernel default.
	RmemMax func() (uint64, bool)
	// IPVersion 4 or 6 asks a family; 0: IPv4 when the answer has one, else IPv6 (brief 4.1).
	IPVersion int
}

// downSequence and upSequence are each stream's request lengths, as Python's engine sent them
// (nmb/speed/cloudflare.py: one 100 MB GET or 25 MB POST after the other, no ramp). CF-PI,
// 2026-12-05, live on the Pi: the edge sometimes leaves a request on a working connection
// without a first byte (row 106: stream 1 at its 9th request, stream 2 at its 19th, both inside
// the window), so every request is a chance to lose the stream. Cloudflare's own 1e5..2.5e7
// ramp (decision of 2026-12-03, taken while the engine sent no Referer and the edge answered a
// 100 MB request with 403) made 8 to 18 requests per stream and phase; 100 MB makes 2 to 5.
// The window method is unchanged: bytes counted in [t0+2 s, t0+8 s] over 4 keep-alive streams.
func downSequence() []int { return []int{downRequest} }
func upSequence() []int   { return []int{upRequest} }

// Engine is the Cloudflare engine. down and up are the request size sequences (downSequence,
// upSequence; tests shorten them so that requests end inside a fake-clock window).
type Engine struct {
	d    Deps
	down []int
	up   []int
}

// New checks the parts.
func New(d Deps) (*Engine, error) {
	if d.Random == nil || d.UserAgent == "" {
		return nil, errors.New("cloudflare: Random and UserAgent are required")
	}
	if d.IPVersion != 0 && d.IPVersion != 4 && d.IPVersion != 6 {
		return nil, errors.New("cloudflare: IPVersion must be 0, 4 or 6")
	}
	if d.Host == "" {
		d.Host = DefaultHost
	}
	if d.TCPInfo == nil {
		d.TCPInfo = readTCPInfo
	}
	if d.OutQ == nil {
		d.OutQ = readOutQ
	}
	return &Engine{d: d, down: downSequence(), up: upSequence()}, nil
}

// Code returns "cloudflare".
func (e *Engine) Code() string { return Code }

func (e *Engine) log(event, class string) {
	if e.d.Logf != nil {
		e.d.Logf(event, class)
	}
}

// Run runs one test: resolve, prepare, idle latency, download, upload (brief 4.4).
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Dial == nil || req.Clock == nil {
		return speed.Result{}, errors.New("cloudflare: Dial and Clock are required")
	}
	ctx, cancel := req.Clock.WithTimeout(ctx, runDeadline)
	defer cancel()
	r := newRun(e, &req, cancel)
	if !req.Budget.Decided {
		return r.fail(speed.ReasonBudgetUndecided), nil
	}
	if !req.Budget.Unlimited && req.Budget.MaxBytes == 0 {
		return r.fail(speed.ReasonDataBudget), nil
	}
	if err := r.seed(); err != nil {
		return r.fail(speed.ReasonProtocolError), nil
	}
	if reason := r.resolve(ctx); reason != "" {
		return r.fail(reason), nil
	}
	if reason := r.meta(ctx); reason != "" {
		return r.fail(reason), nil
	}
	r.idle(ctx)
	down, up := r.directions(ctx)
	return r.result(ctx, down, up), nil
}

// directions runs the asked directions: download, then upload.
func (r *run) directions(ctx context.Context) (down, up *dirResult) {
	dir := r.req.Plan.Direction
	if dir == "" || dir == speed.DirectionBidir {
		dir = speed.DirectionBoth
	}
	if dir == speed.DirectionDown || dir == speed.DirectionBoth {
		down = r.phase(ctx, true)
	}
	if r.stopped(ctx) {
		return down, up
	}
	if dir == speed.DirectionUp || dir == speed.DirectionBoth {
		if !r.uploadFits(down) {
			r.mu.Lock()
			r.rec.UploadSkipped = true
			r.mu.Unlock()
			return down, &dirResult{reason: speed.ReasonDataBudget}
		}
		up = r.phase(ctx, false)
	}
	return down, up
}

// stopped: a refusal, the budget or a cancel ends the run.
func (r *run) stopped(ctx context.Context) bool {
	return ctx.Err() != nil || r.refused.Load() != nil || r.budget.Load()
}
