package routerd

import (
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
)

// The store of the web page's own speed settings and the rate limit of its actions (package
// RT-WEB-2, webactions.go). The store is the one place the actions write: one small file in the
// folder Stick opens, through statefile's handle; no path is named here.

// WebSettings is where the page's own settings live (brief D2): one small file in the data
// stick's folder, written only here. The zero value has no stick: nothing can be saved.
type WebSettings struct {
	// Stick opens the data stick's folder when it is mounted (speedstore.Mount.Open).
	Stick func() (*statefile.Dir, error)
	// Rule is the owner, group and mode of the file (the size is this package's).
	Rule statefile.FileRule
	// Limits narrow the ranges of the values (the engine's limits).
	Limits speedconf.WebLimits
}

// The three things done with the file.
const (
	fileRead = iota
	fileWrite
	fileRemove
)

// use opens the stick's folder and does one thing with the override file; without the stick the
// error is speedconf.ErrNoStick. A link, a folder, a file with more than one link, of another
// owner or over the size is refused by statefile's read; removing a file that is not there is done.
func (w WebSettings) use(what int, data []byte) ([]byte, error) {
	if w.Stick == nil {
		return nil, speedconf.ErrNoStick
	}
	dir, err := w.Stick()
	if err != nil {
		return nil, errors.Join(speedconf.ErrNoStick, err)
	}
	defer func() { _ = dir.Close() }()
	rule := w.Rule
	rule.MaxBytes = speedconf.MaxOverrideBytes
	switch what {
	case fileWrite:
		return nil, dir.WriteAtomic(speedconf.OverrideFile, data, rule)
	case fileRemove:
		if err = dir.Remove(speedconf.OverrideFile); statefile.ReasonOf(err) == statefile.ReasonMissing {
			err = nil
		}
		return nil, err
	}
	return dir.Read(speedconf.OverrideFile, rule)
}

// Read reads the override's bytes (speedconf.Overlay's Read).
func (w WebSettings) Read() ([]byte, error) { return w.use(fileRead, nil) }

// Overlay is the reader of the override for speedconf.ReadMerged.
func (w WebSettings) Overlay() speedconf.Overlay {
	return speedconf.Overlay{Read: w.Read, Limits: w.Limits}
}

func (w WebSettings) write(raw []byte) error {
	_, err := w.use(fileWrite, raw)
	return err
}

func (w WebSettings) remove() error {
	_, err := w.use(fileRemove, nil)
	return err
}

// rate is one limit: at least gap between two accepted events, and at most most in actionWindow
// (most 0: the gap alone, and only the last event is kept).
type rate struct {
	gap  time.Duration
	most int
	at   []clock.Mono // the accepted events of the last window, oldest first
}

// wait is how long until the next event may be accepted (0 or less: now).
func (r *rate) wait(now clock.Mono) time.Duration {
	for len(r.at) > 0 && now.Sub(r.at[0]) >= actionWindow {
		r.at = r.at[1:]
	}
	n := len(r.at)
	if n == 0 {
		return 0
	}
	wait := r.gap - now.Sub(r.at[n-1])
	if r.most > 0 && n >= r.most {
		wait = max(wait, actionWindow-now.Sub(r.at[0]))
	}
	return wait
}

func (r *rate) add(now clock.Mono) {
	if r.most == 0 {
		r.at = r.at[:0]
	}
	r.at = append(r.at, now)
}

// jobRunner is what the actions use of the speed-test runner.
type jobRunner interface {
	SubmitFrom(o budget.Origin) (int64, bool, error)
	Job(id int64) (runner.JobView, bool)
	Stop(id int64) []int64
}

// webSeen is what the last read of the settings said of the web's switch and override; every
// reader of the settings (the runner at each evaluation, an action) notes it, the record shows it.
type webSeen struct {
	mu                sync.Mutex
	actions, settings string
}

func (w *webSeen) note(s *speedconf.Settings) {
	w.mu.Lock()
	w.actions, w.settings = s.Web.Actions, s.Override.State
	w.mu.Unlock()
}

func (w *webSeen) get() (actions, settings string) {
	w.mu.Lock()
	actions, settings = w.actions, w.settings
	w.mu.Unlock()
	return actions, settings
}
