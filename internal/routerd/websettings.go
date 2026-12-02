package routerd

import (
	"sync"
	"time"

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
func (w *WebSettings) use(what int, data []byte) ([]byte, error) {
	if w.Stick == nil {
		return nil, speedconf.ErrNoStick
	}
	dir, err := w.Stick()
	if err != nil {
		return nil, speedconf.ErrNoStick // why it is not there is the speed store's to say (speed_stick)
	}
	rule := w.Rule
	rule.MaxBytes = speedconf.MaxOverrideBytes
	switch what {
	case fileRemove:
		if err = dir.Remove(speedconf.OverrideFile); statefile.ReasonOf(err) == statefile.ReasonMissing {
			err = nil
		}
	case fileWrite:
		err = dir.WriteAtomic(speedconf.OverrideFile, data, rule)
	default:
		data, err = dir.Read(speedconf.OverrideFile, rule)
	}
	_ = dir.Close()
	return data, err
}

// Read reads the override's bytes (speedconf.Overlay's Read).
func (w WebSettings) Read() ([]byte, error) { return w.use(fileRead, nil) }

// Overlay is the reader of the override for speedconf's merged read.
func (w WebSettings) Overlay() speedconf.Overlay {
	return speedconf.Overlay{Read: w.Read, Limits: w.Limits}
}

// rate is one limit: at least gap between two counted events, and at most most of them in
// window. The times are the monotonic time since the actions were made (webActions.now).
type rate struct {
	gap, window time.Duration
	most        int
	at          []time.Duration // the counted events of the last window, oldest first
}

// wait is how long until the next event may be counted (0 or less: now).
//
//go:noinline
func (r *rate) wait(now time.Duration) time.Duration {
	for len(r.at) > 0 && now-r.at[0] >= r.window {
		r.at = r.at[1:]
	}
	n := len(r.at)
	if n == 0 {
		return 0
	}
	wait := r.gap - (now - r.at[n-1])
	if n >= r.most {
		wait = max(wait, r.window-(now-r.at[0]))
	}
	return wait
}

//go:noinline
func (r *rate) add(now time.Duration) { r.at = append(r.at, now) }

// take counts an event now when it may be counted, and gives the wait when not.
func (r *rate) take(now time.Duration) time.Duration {
	wait := r.wait(now)
	if wait <= 0 {
		r.add(now)
	}
	return wait
}

// jobRunner is what the actions use of the speed-test runner.
type jobRunner interface {
	SubmitFrom(o budget.Origin) (int64, bool, error)
	Job(id int64) (runner.JobView, bool)
	Stop(id int64) []int64
}

// webSeen is what the last read of the settings said of the web's switch and override; every
// reader of the settings (the runner at each evaluation, an action) notes it, the record shows
// it. It also notes a [web] actions word that is not one of the three: once for each change of
// root's file that has such a word (fix round 2, finding 11), for the loop to log.
type webSeen struct {
	_                 [0]func() // not comparable: no equality code is generated for it (the router build's size)
	mu                sync.Mutex
	actions, settings string
	bad, warn         bool
	badSum            uint64 // the sum of root's file that had the bad word
}

func (w *webSeen) note(s *speedconf.Settings) {
	w.mu.Lock()
	w.actions, w.settings = s.Web.Actions, s.Override.State
	if s.Web.ActionsBad && (!w.bad || s.Sum != w.badSum) {
		w.warn = true
	}
	w.bad, w.badSum = s.Web.ActionsBad, s.Sum
	w.mu.Unlock()
}

func (w *webSeen) get() (actions, settings string) {
	w.mu.Lock()
	actions, settings = w.actions, w.settings
	w.mu.Unlock()
	return actions, settings
}

// takeWarn: a bad actions word was read that no line was written for yet.
func (w *webSeen) takeWarn() bool {
	w.mu.Lock()
	warn := w.warn
	w.warn = false
	w.mu.Unlock()
	return warn
}
