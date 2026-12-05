//go:build !router

package llmbundle

import (
	"context"
	"errors"
	"nmb/internal/netd/geoip"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/redact"
)

// Errors of Make.
var (
	ErrBusy       = errors.New("llmbundle: a bundle is being made")
	ErrNoScrubber = errors.New("llmbundle: no scrubber")
	errDeps       = errors.New("llmbundle: a clock and a file reader are needed")
	errPanic      = errors.New("internal fault")
	errNoSource   = errors.New("no source on this box")
)

// Name is the file's name.
const Name = "nmb-llm-summary.md"

// reuseActive is how long the last fresh probes are taken again instead of sent again.
const reuseActive = 60 * time.Second

const cutMark = "\n… (cut at the size limit)\n"

// Builder makes bundles, one at a time.
type Builder struct {
	d      Deps
	mu     sync.Mutex
	last   active
	lastAt clock.Mono
}

// New makes a builder.
func New(d Deps) (*Builder, error) {
	if d.Clock == nil || d.Files == nil {
		return nil, errDeps
	}
	return &Builder{d: d}, nil
}

// Make puts one bundle together and scrubs it. ErrBusy while another is being made.
func (b *Builder) Make(ctx context.Context, o Options) (string, error) {
	if !b.mu.TryLock() {
		return "", ErrBusy
	}
	defer b.mu.Unlock()
	in := b.gather(ctx, o)
	text := render(ctx, in)
	sc, err := redact.BuildScrubber(redact.ProfileLLM, append(needlesOf(in.set), publicNeedles(in)...))
	if err != nil {
		return "", ErrNoScrubber
	}
	return Cut(string(sc.Scrub(nil, []byte(text))), MaxBytes), nil
}

// input is everything the sections read, gathered once.
type input struct {
	d       *Deps
	now     time.Time
	fresh   bool
	hist    History
	histErr error
	set     settingsView
	setErr  error
	links   []Link
	linkErr error
	routes  routes
	act     active
	geo     geoip.Info
	geoErr  error
}

// gather reads the shared sources and, for a fresh bundle, runs the active probes.
func (b *Builder) gather(ctx context.Context, o Options) *input {
	in := &input{d: &b.d, now: b.d.Clock.Wall(), fresh: o.Fresh}
	in.set, in.setErr = loadSettings(ctx, b.d)
	in.hist, in.histErr = b.loadHistory(ctx, in.now)
	if b.d.Links != nil {
		in.links, in.linkErr = b.d.Links()
	} else {
		in.linkErr = errNoSource
	}
	in.routes = readRoutes(b.d.Files)
	if b.d.Geo != nil {
		in.geo, in.geoErr = b.d.Geo(ctx)
	}
	if o.Fresh {
		in.act = b.activeOnce(ctx, in)
	}
	return in
}

func (b *Builder) loadHistory(ctx context.Context, now time.Time) (History, error) {
	if b.d.History == nil {
		return History{}, errNoSource
	}
	ctx, cancel := b.d.Clock.WithTimeout(ctx, historyLimit)
	defer cancel()
	return b.d.History(ctx, now.Add(-Window).UnixMilli(), now.UnixMilli())
}

// activeOnce runs the probes, or takes the last results again within reuseActive.
func (b *Builder) activeOnce(ctx context.Context, in *input) active {
	now := b.d.Clock.Mono()
	if b.last.ran && !b.lastAt.IsZero() && now.Sub(b.lastAt) < reuseActive {
		return b.last
	}
	ctx, cancel := b.d.Clock.WithTimeout(ctx, activeLimit)
	defer cancel()
	b.last, b.lastAt = runActive(ctx, b.d.Probes, gatewayOf(in), b.d.Clock.Wall()), now
	return b.last
}

// Cut is text at most max bytes, cut at a line end with a mark.
func Cut(text string, max int) string {
	if len(text) <= max {
		return text
	}
	keep := text[:max-len(cutMark)]
	if i := strings.LastIndexByte(keep, '\n'); i >= 0 {
		keep = keep[:i]
	}
	return keep + cutMark
}

// sectionResult is what one guarded section gave.
type sectionResult struct {
	lines []string
	err   error
}

// guarded runs one section's writer under its own time limit; a fault or the limit becomes one
// "not available" line, so one part never fails the whole bundle.
func guarded(ctx context.Context, clk clock.Clock, limit time.Duration, f func(context.Context) ([]string, error)) []string {
	ctx, cancel := clk.WithTimeout(ctx, limit)
	defer cancel()
	ch := make(chan sectionResult, 1)
	go func() {
		defer func() {
			if recover() != nil { // a collector's fault is reported in its section, not raised
				ch <- sectionResult{err: errPanic}
			}
		}()
		l, err := f(ctx)
		ch <- sectionResult{l, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return append(r.lines, na(reasonOf(r.err)))
		}
		return bounded(r.lines, maxSectionLen)
	case <-ctx.Done():
		return []string{na("time limit")}
	}
}

// reasonOf is an error as a short reason (scrubbed with the rest of the text).
func reasonOf(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "time limit"
	}
	s := flat(err.Error())
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// publicNeedles are the public addresses the bundle knows (the STUN mapping, the speed tests'
// client addresses): masked as exact values too (Python's _mask_sensitive), also where the
// scrubber's address rule would not call them public.
func publicNeedles(in *input) redact.Needles {
	var vals []string
	if in.act.stun.Mapped.IsValid() {
		vals = append(vals, in.act.stun.Mapped.Addr().String())
	}
	for _, r := range in.hist.Speeds {
		vals = append(vals, str(r.ClientIP), str(r.ClientIPv6))
	}
	vals = append(vals, in.geo.IP)
	var out redact.Needles
	for _, v := range vals {
		if v != "" {
			out = append(out, redact.Needle{Key: "public_ip", Value: v, Kind: redact.KindPublicIP})
		}
	}
	return out
}
