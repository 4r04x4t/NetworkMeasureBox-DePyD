package fulld

import (
	"context"
	"sync"
)

// diagLive holds the diagnostics area's maker once the web area is built.
type diagLive struct {
	mu   sync.Mutex
	make func(context.Context) (string, bool)
}

func (d *diagLive) set(f func(context.Context) (string, bool)) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.make = f
	d.mu.Unlock()
}

// text is the Markdown; false: no area or no scrubber.
func (d *diagLive) text(ctx context.Context) (string, bool) {
	if d == nil {
		return "", false
	}
	d.mu.Lock()
	f := d.make
	d.mu.Unlock()
	if f == nil {
		return "", false
	}
	return f(ctx)
}
