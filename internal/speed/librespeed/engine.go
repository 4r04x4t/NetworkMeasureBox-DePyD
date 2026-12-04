package librespeed

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/speed"
)

// Code is the engine code (F-04b engine list, brief M-17 B3).
const Code = "librespeed"

// Defaults of the measurement (brief M-17 2, 3.6; sources in TestConstantsMatchUpstream).
const (
	defaultStreams   = 6 // worker xhr_dlMultistream (PERF; was 4, Python cloudflare.py)
	maxUpStreams     = 3
	maxStreams       = 8
	defaultWindow    = 10 * time.Second
	minWindow        = 5 * time.Second
	maxWindow        = 15 * time.Second
	graceDown        = 1500 * time.Millisecond
	graceUp          = 3 * time.Second
	streamStagger    = 200 * time.Millisecond
	retryDelay       = 200 * time.Millisecond
	ckSize           = 100
	uploadBlob       = 20 << 20
	minUploadBlob    = 1 << 20 // the smallest body after 413 answers (PERF)
	pingCount        = 10
	pingTimeout      = 2 * time.Second
	overheadFactor   = 1.06
	impossibleMargin = 1.05
)

// DefaultListURL is the public list (librespeed/speedtest-cli default); wellKnownURL its fallback.
const (
	DefaultListURL = "https://librespeed.org/backend-servers/servers.php"
	wellKnownURL   = "https://librespeed.org/.well-known/librespeed"
)

// Config is the engine's part of [speedtest] (brief M-17 section 6).
type Config struct {
	Server    string        // librespeed_server: list id or host; "" = nearest
	Servers   []string      // librespeed_servers: the owner's servers
	Streams   int           // librespeed_streams: download streams 1..8; upload min(n, 3)
	Window    time.Duration // librespeed_duration
	AllowHTTP bool          // librespeed_allow_http
	ListURL   string        // librespeed_list_url; "" = built-in table only
	GetIP     bool          // librespeed_getip
}

// DefaultConfig is the brief's defaults.
func DefaultConfig() Config {
	return Config{Streams: defaultStreams, Window: defaultWindow, AllowHTTP: true, ListURL: DefaultListURL}
}

// Deps are the engine's outside parts.
type Deps struct {
	Random  func([]byte) error // kernel random (cache-busting query, upload block)
	Version string             // User-Agent, "NetworkMeasureBox/<version>"
	Store   Store              // list cache; nil = no cache
	Roots   RootPool           // nil = system roots (tests pass a test CA)
	Logf    func(code string)  // codes only, never an address or URL; nil = none
}

// Engine is the LibreSpeed engine.
type Engine struct {
	deps Deps
	cfg  Config
	own  []Server
}

// New checks the configuration and returns the engine.
func New(deps Deps, cfg Config) (*Engine, error) {
	if deps.Random == nil || deps.Version == "" {
		return nil, errors.New("librespeed: Random and Version are required")
	}
	if cfg.Streams < 1 || cfg.Streams > maxStreams || cfg.Window < minWindow || cfg.Window > maxWindow {
		return nil, errors.New("librespeed: streams or window out of range")
	}
	e := &Engine{deps: deps, cfg: cfg}
	var dropped int
	e.own, dropped = ParseOwn(cfg.Servers)
	if dropped > 0 {
		e.log("own_server_dropped")
	}
	return e, nil
}

// Code returns "librespeed".
func (e *Engine) Code() string { return Code }

func (e *Engine) log(code string) {
	if e.deps.Logf != nil {
		e.deps.Logf(code)
	}
}

// run is the state of one Run.
type run struct {
	e       *Engine
	req     *speed.Request
	down    atomic.Uint64
	up      atomic.Uint64
	mu      sync.Mutex
	meterMu sync.Mutex // orders the Meter stores: the last one holds the newest counts
	cancels []context.CancelFunc
	budget  atomic.Bool
	rec     record
}

// account adds n payload bytes and stops the transfers at the budget.
func (r *run) account(n int, down bool) {
	if n <= 0 {
		return
	}
	if down {
		r.down.Add(uint64(n)) // #nosec G115 -- n > 0
	} else {
		r.up.Add(uint64(n)) // #nosec G115 -- n > 0
	}
	// Load and store under one lock: unlocked, a stream preempted between its load and its
	// store could overwrite another stream's newer figure, and the Meter ended below the usage
	// (gate main+int/2, armv7 under QEMU).
	r.meterMu.Lock()
	u := r.usage()
	if r.req.Meter != nil {
		r.req.Meter.Store(u)
	}
	r.meterMu.Unlock()
	b := r.req.Budget
	if !b.Unlimited && u.BytesDown+u.BytesUp >= b.MaxBytes && !r.budget.Swap(true) {
		r.mu.Lock()
		for _, c := range r.cancels {
			c()
		}
		r.mu.Unlock()
	}
}

func (r *run) usage() speed.Usage { return speed.Usage{BytesDown: r.down.Load(), BytesUp: r.up.Load()} }

// budgetCtx is a context the budget stop cancels.
func (r *run) budgetCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.cancels = append(r.cancels, cancel)
	r.mu.Unlock()
	if r.budget.Load() {
		cancel()
	}
	return c, cancel
}

// Run runs one LibreSpeed test: list, choice, ping, download, upload.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Dial == nil || req.Clock == nil {
		return speed.Result{}, errors.New("librespeed: Dial and Clock are required")
	}
	r := &run{e: e, req: &req}
	if !req.Budget.Decided {
		return r.finish(speed.ReasonBudgetUndecided, nil, nil), nil
	}
	if !req.Budget.Unlimited && req.Budget.MaxBytes == 0 {
		return r.finish(speed.ReasonDataBudget, nil, nil), nil
	}
	servers, err := r.candidates(ctx)
	if err != nil {
		return r.finish(reasonOf(err), nil, nil), nil
	}
	ch, err := r.choose(ctx, servers)
	if err != nil {
		return r.finish(reasonOf(err), nil, refusalOf(err)), nil
	}
	r.rec.server(ch)
	r.ping(ctx, ch)
	r.getIP(ctx, ch)
	down, up := r.directions(ctx, ch)
	return r.result(ch, down, up), nil
}

// directions runs the asked directions in order (download, then upload).
func (r *run) directions(ctx context.Context, ch choice) (down, up *dirResult) {
	dir := r.req.Plan.Direction
	if dir == "" || dir == speed.DirectionBidir {
		dir = speed.DirectionBoth
	}
	n, window := r.plan()
	if dir == speed.DirectionDown || dir == speed.DirectionBoth {
		down = r.transfer(ctx, ch, true, n, window)
	}
	if dir == speed.DirectionUp || dir == speed.DirectionBoth {
		up = r.transfer(ctx, ch, false, min(n, maxUpStreams), window)
	}
	return down, up
}

// plan is the stream count and window: the request's when given, else the configuration's.
func (r *run) plan() (int, time.Duration) {
	n, w := r.e.cfg.Streams, r.e.cfg.Window
	if p := r.req.Plan.Streams; p >= 1 && p <= maxStreams {
		n = p
	}
	if d := r.req.Plan.Duration; d >= minWindow && d <= maxWindow {
		w = d
	}
	return n, w
}

func refusalOf(err error) *speed.Refused {
	var f *failure
	if errors.As(err, &f) {
		return f.refused
	}
	return nil
}
