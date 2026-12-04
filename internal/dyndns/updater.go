//go:build !router

package dyndns

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Limits of one update and of the loop.
const (
	MaxAnswer      = 4 << 10
	requestTimeout = 15 * time.Second
	// recheck is how often a switched-off or unconfigured updater reads its settings again.
	recheck   = time.Minute
	userAgent = "NetworkMeasureBox-DynDNS"
)

// Getter sends one GET and answers the status and at most MaxAnswer bytes of the body. Its error
// must never be shown: it may hold the address, and so the token.
type Getter func(ctx context.Context, url string) (int, []byte, error)

// Deps are the updater's parts.
type Deps struct {
	Clock    clock.Clock
	Settings func() Settings
	Get      Getter // nil: HTTPSGet
}

// Status is the last update's outcome; a field not known is absent.
type Status struct {
	Result string `json:"result"`
	LastTS int64  `json:"last_ts,omitempty"` // wall seconds of the last attempt
	IP     string `json:"ip,omitempty"`      // the address DuckDNS reports
	Fails  int64  `json:"fails"`             // attempts failed in a row
	FQDN   string `json:"fqdn,omitempty"`
}

// Updater runs the updates.
type Updater struct {
	d    Deps
	wake chan struct{}
	mu   sync.Mutex
	st   Status
}

// New makes an updater; Run starts it.
func New(d Deps) (*Updater, error) {
	if d.Clock == nil || d.Settings == nil {
		return nil, errors.New("dyndns: clock and settings are needed")
	}
	if d.Get == nil {
		d.Get = HTTPSGet
	}
	return &Updater{d: d, wake: make(chan struct{}, 1), st: Status{Result: ResultOff}}, nil
}

// Wake asks for an update now (settings saved, "update now").
func (u *Updater) Wake() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// Status is the last outcome.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

// Run updates until ctx ends: once at start, then each interval or when woken.
func (u *Updater) Run(ctx context.Context) {
	for {
		wait := u.step(ctx)
		t := u.d.Clock.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-u.wake:
		case <-t.C():
		}
		t.Stop()
	}
}

// step makes one attempt if the settings allow it and answers the wait until the next one.
func (u *Updater) step(ctx context.Context) time.Duration {
	s := u.d.Settings()
	switch {
	case !s.Enabled:
		u.set(Status{Result: ResultOff})
		return recheck
	case !s.Ready():
		u.set(Status{Result: ResultNotConfigured})
		return recheck
	}
	u.Once(ctx, s)
	return time.Duration(max(s.IntervalMin, 1)) * time.Minute
}

func (u *Updater) set(st Status) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.st = st
}

// Once sends one update with s and records the outcome.
func (u *Updater) Once(ctx context.Context, s Settings) Status {
	link, ok := RequestURL(s)
	if !ok {
		u.set(Status{Result: ResultNotConfigured})
		return u.Status()
	}
	cctx, cancel := u.d.Clock.WithTimeout(ctx, requestTimeout)
	code, body, err := u.d.Get(cctx, link)
	cancel()
	res, ip := ResultUnreachable, ""
	if err == nil {
		res, ip = ParseAnswer(s.Provider, code, body)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fails := int64(0)
	if res != ResultOK && res != ResultNoChange {
		fails = u.st.Fails + 1
	}
	u.st = Status{Result: res, LastTS: u.d.Clock.Wall().Unix(), IP: ip, Fails: fails, FQDN: s.FQDN()}
	return u.st
}

// HTTPSGet is one GET over verified TLS 1.2+, no proxy, no redirect followed, the own identity.
func HTTPSGet(ctx context.Context, link string) (int, []byte, error) {
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, Proxy: nil,
		ResponseHeaderTimeout: requestTimeout, DisableKeepAlives: true}
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return 0, nil, errors.New("dyndns: bad request")
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, errors.New("dyndns: unreachable") // the transport's error holds the address
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxAnswer))
	if err != nil {
		return 0, nil, errors.New("dyndns: answer not read")
	}
	return resp.StatusCode, body, nil
}
