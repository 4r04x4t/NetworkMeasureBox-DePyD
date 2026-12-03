//go:build !router

// Package rtr is the RTR-NetTest engine of the general build (package M-08, brief M-08): RTR's
// control API (settings, testRequest, result), the consent to RTR's terms and the client UUID
// per control service, the RMBT test of internal/speed/rtr/rmbt and the row. Every socket goes
// through the run's bound dialer; TLS is verified on every connection; nothing is retried over
// another route; no process is started.
package rtr

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"nmb/internal/speed"
)

// Code is the engine code (F-04b engine list).
const Code = "rtr"

// EngineVersion is the engine's record version (a row's engine_version).
const EngineVersion = "m08.1"

// DefaultControlURL is RTR's control service, the international default (brief 4.5).
const DefaultControlURL = "https://c01.netztest.at"

// The engine's reason codes (brief 4.8; proposals for spec/codes/speed_reason.json, B3).
const (
	ReasonTermsNotAccepted   speed.Reason = "rtr_terms_not_accepted"
	ReasonTermsChanged       speed.Reason = "rtr_terms_changed"
	ReasonControlUnreachable speed.Reason = "rtr_control_unreachable"
	ReasonControlHTTP        speed.Reason = "rtr_control_http"
	ReasonRefused            speed.Reason = "rtr_refused"
	ReasonControlError       speed.Reason = "rtr_control_error"
	ReasonBadParameters      speed.Reason = "rtr_bad_parameters"
	ReasonTLSFailed          speed.Reason = "rtr_tls_failed"
	ReasonConnectFailed      speed.Reason = "rtr_connect_failed"
	ReasonTokenRefused       speed.Reason = "rtr_token_refused"
	ReasonProtocol           speed.Reason = "rtr_protocol"
	ReasonPhaseFailed        speed.Reason = "rtr_phase_failed"
	ReasonTimeout            speed.Reason = "rtr_timeout"
)

// Config is the engine's settings (brief 8, B1: the [rtr] keys do not exist yet; the daemon
// gives the default service and no server choice).
type Config struct {
	ControlURL string // https://<host>[:<port>]
	ServerUUID string // prefer_server; "" = RTR chooses
	// IntervalMin is the schedule interval of the engine in minutes (loop mode's max_delay).
	IntervalMin int64
}

// Deps are the engine's outside parts.
type Deps struct {
	Random  func([]byte) error // kernel random (upload data)
	Version string             // User-Agent and software version, "NetworkMeasureBox/<rev>"
	State   State              // per-service consent, UUID and loop series
	Roots   *x509.CertPool     // nil = system roots (tests pass a test CA)
	Logf    func(code string)  // codes only, never a UUID, token or address; nil = none
}

// Engine is the RTR engine.
type Engine struct {
	deps Deps
	cfg  Config
	svc  Service
}

// New checks the configuration and returns the engine.
func New(deps Deps, cfg Config) (*Engine, error) {
	if deps.Random == nil || deps.Version == "" || deps.State == nil {
		return nil, errors.New("rtr: Random, Version and State are required")
	}
	if cfg.ControlURL == "" {
		cfg.ControlURL = DefaultControlURL
	}
	svc, err := ParseControlURL(cfg.ControlURL)
	if err != nil {
		return nil, err
	}
	if cfg.ServerUUID != "" && !isUUID(cfg.ServerUUID) {
		return nil, errors.New("rtr: server_uuid is not a UUID")
	}
	return &Engine{deps: deps, cfg: cfg, svc: svc}, nil
}

// Code returns "rtr".
func (e *Engine) Code() string { return Code }

// ControlURL is the configured control service's URL.
func (e *Engine) ControlURL() string { return e.cfg.ControlURL }

// Service is the configured control service.
func (e *Engine) Service() Service { return e.svc }

func (e *Engine) log(code string) {
	if e.deps.Logf != nil {
		e.deps.Logf(code)
	}
}

// handshake runs a verified TLS 1.2+ handshake: system roots unless Deps.Roots, the name (or IP
// literal, checked against the IP SANs) of the host. There is no path without verification.
func (e *Engine) handshake(ctx context.Context, raw net.Conn, host string) (net.Conn, error) {
	roots := e.deps.Roots
	if roots == nil {
		var err error
		if roots, err = x509.SystemCertPool(); err != nil {
			return nil, errors.New("no system certificate pool")
		}
	}
	tc := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: roots})
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return tc, nil
}

// run is the state of one Run.
type run struct {
	e       *Engine
	req     *speed.Request
	down    atomic.Uint64
	up      atomic.Uint64
	meterMu sync.Mutex
	stopped atomic.Bool // the byte budget stopped the run
	cancel  context.CancelFunc
}

// account adds wire bytes and stops the run at the budget (M-05's limit for scheduled runs).
func (r *run) account(n int, down bool) {
	if n <= 0 {
		return
	}
	if down {
		r.down.Add(uint64(n)) // #nosec G115 -- n > 0
	} else {
		r.up.Add(uint64(n)) // #nosec G115 -- n > 0
	}
	r.meterMu.Lock()
	u := r.usage()
	if r.req.Meter != nil {
		r.req.Meter.Store(u)
	}
	r.meterMu.Unlock()
	b := r.req.Budget
	if !b.Unlimited && u.BytesDown+u.BytesUp >= b.MaxBytes && !r.stopped.Swap(true) && r.cancel != nil {
		r.cancel()
	}
}

func (r *run) usage() speed.Usage { return speed.Usage{BytesDown: r.down.Load(), BytesUp: r.up.Load()} }

// countConn counts the wire bytes of one socket (TLS included) for the cap.
type countConn struct {
	net.Conn
	r *run
}

func (c countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.r.account(n, true)
	return n, err
}

func (c countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.r.account(n, false)
	return n, err
}

// dialCounted dials address through the run's bound dialer; its bytes are counted.
func (r *run) dialCounted(ctx context.Context, address string) (net.Conn, error) {
	c, err := r.req.Dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return countConn{Conn: c, r: r}, nil
}

// Run runs one RTR test (brief 4.1).
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Dial == nil || req.Clock == nil {
		return speed.Result{}, errors.New("rtr: Dial and Clock are required")
	}
	r := &run{e: e, req: &req}
	rec := &record{Engine: "rtr-native", ServiceID: e.svc.ID}
	if !req.Budget.Decided {
		return r.fail(rec, speed.ReasonBudgetUndecided, nil), nil
	}
	if !req.Budget.Unlimited && req.Budget.MaxBytes == 0 {
		return r.fail(rec, speed.ReasonDataBudget, nil), nil
	}
	consent, ok := Consent(e.deps.State, e.svc)
	if !ok {
		e.log("rtr_terms_not_accepted")
		res := r.fail(rec, ReasonTermsNotAccepted, nil)
		res.NoRow = true
		return res, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.cancel = cancel
	return r.measure(ctx, &consent, rec), nil
}
