//go:build !router

package capture

import (
	"encoding/json"
	"io"
	"time"
)

// Helper is nmb-capture's work on one start of the unit: it reads nmbd's request and runs it
// once. A stop, an empty or a refused request, or a request already handled (the unit started
// again with the same file) starts nothing.
type Helper struct {
	F     Folder
	Links func() []string
	Open  func(iface string) (Source, error)
	Now   func() time.Time
}

// Once handles the current request; false when nothing was started.
func (h Helper) Once() (Status, bool) {
	b, err := h.F.ReadSmall(WantName, WantMax)
	if err != nil || len(b) == 0 {
		return Status{}, false
	}
	w, err := ParseWant(b)
	prev, perr := h.F.ReadStatus()
	if err == nil && (w.Action == ActStop || perr == nil && prev.ID == w.ID) {
		return Status{}, false
	}
	d := h.deps()
	if err != nil {
		return d.finish(Status{Classes: map[string]Count{}}, StRefused, ReasonBadRequest), true
	}
	return Run(d, w), true
}

func (h Helper) deps() Deps {
	return Deps{Links: h.Links, Open: h.Open, Now: h.Now,
		Create:  func() (io.WriteCloser, error) { return h.F.Create(PcapName) },
		Remove:  func() { _ = h.F.Remove(PcapName) },
		Publish: func(st Status) error { return h.F.WriteAtomic(StatusName, mustJSON(st)) },
		Stopped: h.stopped}
}

// stopped: the request file now holds a stop (any newer request ends the running one).
func (h Helper) stopped(id string) bool {
	b, err := h.F.ReadSmall(WantName, WantMax)
	if err != nil {
		return false
	}
	w, err := ParseWant(b)
	return err == nil && w.ID != id
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
