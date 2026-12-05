//go:build !router

package client

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speedstore"
)

// The status codes (brief S-13 8.2; never sentences). no_box_id and store_unavailable are this
// form's own: the box has no id yet (the client never makes one), or the rows or the cursor
// cannot be read.
const (
	StateOK               = "ok"
	StateOff              = "off"
	StateNotConfigured    = "not_configured"
	StateNoBoxID          = "no_box_id"
	StateUnreachable      = "unreachable"
	StateCertRefused      = "certificate_refused"   // the pinned fingerprint did not match
	StateCertUntrusted    = "certificate_untrusted" // no pin, and the roots did not vouch for the certificate
	StateTokenRefused     = "token_refused"
	StateBoundOther       = "bound_to_other_token"
	StateRefused          = "refused"
	StateTooLarge         = "too_large"
	StateRateLimited      = "rate_limited"
	StateStorageRefused   = "storage_refused"
	StateBadAnswer        = "bad_answer"
	StateRedirectRefused  = "redirect_refused"
	StateStoreUnavailable = "store_unavailable"
)

// Round limits.
const (
	firstRound  = 30 * time.Second
	maxRequests = 20  // requests in one round (Python's)
	batchRows   = 200 // speed rows in one request before any 413
	refusalHold = 24 * time.Hour
)

// Cursor is how far the rows were taken, for one collector and token (Settings.Key).
type Cursor struct {
	Key     string
	SpeedID int64
}

// Cursors keeps the cursor across restarts.
type Cursors interface {
	Load() (Cursor, error) // a missing cursor is the zero Cursor
	Save(Cursor) error
}

// Source gives speed rows after an id, oldest first, and whether more follow.
type Source func(afterID int64, limit int) ([]speedstore.Row, bool, error)

// Deps are the worker's parts.
type Deps struct {
	Clock    clock.Clock
	Settings func() Settings
	BoxUID   func() string // "" when the box has none
	BoxName  func() string
	Version  string
	Rows     Source
	Cursors  Cursors
	Post     Poster
	Scrub    func(string) string      // nil: none
	Log      func(state, line string) // one line when the state changes; nil: none
}

// Status is the last round's outcome; a member not known is absent.
type Status struct {
	State  string `json:"state"`
	LastTS int64  `json:"last_ts,omitempty"` // wall seconds of the last request
	Sent   int64  `json:"sent"`              // speed rows the last round delivered
	Cursor int64  `json:"cursor"`            // the last speed row id the collector took
}

// Worker sends rounds; one at a time (it owns the cursor).
type Worker struct {
	d      Deps
	wake   chan struct{}
	round  sync.Mutex // held for a whole round
	mu     sync.Mutex // guards the fields below
	st     Status
	hold   clock.Mono // no automatic round before this (Retry-After, a refused token)
	holdOn string     // the settings key the hold belongs to ("" with Retry-After: any)
	force  bool       // the next round ignores a hold (SendNow)
}

// New makes a worker; Run starts it.
func New(d Deps) (*Worker, error) {
	if d.Clock == nil || d.Settings == nil || d.BoxUID == nil || d.Rows == nil || d.Cursors == nil || d.Post == nil {
		return nil, errors.New("collector client: clock, settings, box id, rows, cursors and poster are needed")
	}
	if d.BoxName == nil {
		d.BoxName = func() string { return "" }
	}
	if d.Log == nil {
		d.Log = func(string, string) {}
	}
	return &Worker{d: d, wake: make(chan struct{}, 1), st: Status{State: StateOff}}, nil
}

// Wake asks for a round now (settings saved).
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// SendNow asks for a round now that ignores a hold ("send now" on the page); it returns at once.
func (w *Worker) SendNow() {
	w.mu.Lock()
	w.force = true
	w.mu.Unlock()
	w.Wake()
}

func (w *Worker) takeForce() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.force
	w.force = false
	return f
}

// Status is the last outcome.
func (w *Worker) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.st
}

// Run sends a round 30 s after start, then every interval (at least 5 minutes) or when woken.
func (w *Worker) Run(ctx context.Context) {
	wait := firstRound
	for {
		t := w.d.Clock.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-w.wake:
		case <-t.C():
		}
		t.Stop()
		w.Round(ctx, w.takeForce())
		wait = time.Duration(max(w.d.Settings().IntervalMin, MinInterval)) * time.Minute
	}
}

// Round runs one round; forced ("send now") ignores a hold. It answers the status.
func (w *Worker) Round(ctx context.Context, forced bool) Status {
	w.round.Lock()
	defer w.round.Unlock()
	s := w.d.Settings()
	uid := w.d.BoxUID()
	switch {
	case !s.Enabled:
		return w.set(StateOff, 0)
	case !s.Ready():
		return w.set(StateNotConfigured, 0)
	case uid == "":
		return w.set(StateNoBoxID, 0)
	case !forced && w.held(s.Key()):
		return w.Status()
	}
	cur, err := w.d.Cursors.Load()
	if err != nil {
		return w.set(StateStoreUnavailable, 0)
	}
	if cur.Key != s.Key() {
		cur = Cursor{Key: s.Key()} // another collector or token: from the start
	}
	return w.send(ctx, s, uid, cur)
}

// send makes the round's requests.
func (w *Worker) send(ctx context.Context, s Settings, uid string, cur Cursor) Status {
	batch, sent := batchRows, int64(0)
	for req := 0; req < maxRequests; req++ {
		rows, more, err := w.d.Rows(cur.SpeedID, batch)
		if err != nil {
			return w.set(StateStoreUnavailable, sent)
		}
		body, err := Body(Head{BoxUID: uid, BoxName: w.d.BoxName(), CaseID: s.CaseID, Version: w.d.Version,
			SentAtMs: w.d.Clock.Wall().UnixMilli()}, rows, w.d.Scrub)
		if err == nil && len(body) > MaxBody && batch > 1 {
			batch /= 2
			continue
		}
		if err != nil || len(body) > MaxBody {
			return w.set(StateTooLarge, sent)
		}
		state, ans := w.post(ctx, s, body)
		switch {
		case state == StateTooLarge && batch > 1:
			batch /= 2
			continue
		case state != StateOK:
			w.holdFor(state, s.Key(), ans.RetryAfter)
			return w.set(state, sent)
		}
		if len(rows) > 0 {
			cur.SpeedID = rows[len(rows)-1].ID
			if w.d.Cursors.Save(cur) != nil {
				return w.set(StateStoreUnavailable, sent)
			}
			sent += int64(len(rows))
		}
		if !more || len(rows) == 0 {
			break
		}
	}
	w.mu.Lock()
	w.hold, w.holdOn = clock.Mono{}, ""
	w.mu.Unlock()
	return w.set(StateOK, sent)
}

// post sends one body and reads the answer as a state.
func (w *Worker) post(ctx context.Context, s Settings, body []byte) (string, Answer) {
	cctx, cancel := w.d.Clock.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	pin := ""
	if s.Fingerprint != "" {
		pin = NormalFingerprint(s.Fingerprint)
	}
	ans, err := w.d.Post(cctx, s.Endpoint(), s.Token, pin, body)
	w.mu.Lock()
	w.st.LastTS = w.d.Clock.Wall().Unix()
	w.mu.Unlock()
	if errors.Is(err, ErrPin) {
		return StateCertRefused, ans
	}
	if errors.Is(err, ErrUntrusted) {
		return StateCertUntrusted, ans
	}
	if err != nil && ans.Status == 0 {
		return StateUnreachable, ans
	}
	return StateOf(ans, err), ans
}

// StateOf reads an answer (brief S-13 4.5, 8.2): only 200 with ok true is ok.
func StateOf(a Answer, err error) string {
	switch {
	case err != nil:
		return StateBadAnswer
	case a.Status == 200:
		var m struct {
			OK *bool `json:"ok"`
		}
		if json.Unmarshal(a.Body, &m) != nil || m.OK == nil || !*m.OK {
			return StateBadAnswer
		}
		return StateOK
	case a.Status >= 300 && a.Status < 400:
		return StateRedirectRefused
	}
	codes := map[int]string{401: StateTokenRefused, 403: StateBoundOther, 413: StateTooLarge, 429: StateRateLimited,
		503: StateUnreachable, 507: StateStorageRefused}
	if c, ok := codes[a.Status]; ok {
		return c
	}
	return StateRefused
}

// holdFor stops automatic rounds: a refused token until the settings change or a day passes; a
// Retry-After for its time.
func (w *Worker) holdFor(state, key string, retry time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.d.Clock.Mono()
	switch {
	case state == StateTokenRefused || state == StateBoundOther:
		w.hold, w.holdOn = now.Add(refusalHold), key
	case retry > 0:
		w.hold, w.holdOn = now.Add(retry), ""
	}
}

func (w *Worker) held(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hold.IsZero() || (w.holdOn != "" && w.holdOn != key) {
		return false
	}
	return w.d.Clock.Mono().Before(w.hold)
}

// stateLines are the log lines of the states an owner must act on; they never name the address.
var stateLines = map[string]string{
	StateCertRefused:   "collector upload: the collector's certificate does not match the pinned fingerprint; nothing was sent",
	StateCertUntrusted: "collector upload: the collector's certificate is not trusted (set its fingerprint to pin a self-signed one); nothing was sent",
	StateTokenRefused:  "collector upload: the collector refused the token; sending waits for new settings",
	StateBoundOther:    "collector upload: the collector knows this box with another token",
}

func (w *Worker) set(state string, sent int64) Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	if state != w.st.State {
		if line, ok := stateLines[state]; ok {
			w.d.Log(state, line)
		} else if w.st.State != "" {
			w.d.Log(state, "collector upload: state "+state)
		}
	}
	w.st.State, w.st.Sent = state, sent
	if c, err := w.d.Cursors.Load(); err == nil {
		w.st.Cursor = c.SpeedID
	}
	return w.st
}
