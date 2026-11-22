package redact

import (
	"sync"

	"nmb/platform"
)

// Scrubber masks text by one profile with one needle set (5.2). It is immutable and safe for
// concurrent use; build it once per settings change with BuildScrubber.
type Scrubber struct {
	profile Profile
	needles Needles
	set     *needleSet
	allow   ArgvAllow
	pool    *sync.Pool // *scratch
}

// ArgvAllow reports whether the tool's entry in spec/platform/tools.json names the settings key
// as an allowed argument (4.9; personal, ddns and site needles only).
type ArgvAllow func(tool platform.ToolID, key string) bool

// Option configures a Scrubber.
type Option func(*Scrubber)

// WithArgvAllow sets the allow-list of the argv guard (default: no key is allowed).
func WithArgvAllow(a ArgvAllow) Option { return func(s *Scrubber) { s.allow = a } }

// scratch is the reused memory of one Scrub call.
type scratch struct {
	in    []byte
	out   []byte
	view  []byte
	hold  []byte
	spans []span
	extra []span
	line  []byte
	ctx   []byte
	macs  macTable
}

// BuildScrubber builds the scrubber of a profile over the needles (no regular expression at run
// time, REQ-RM-1430). Over the limits of 4.11 it fails with too_many_needles; the error never
// names a value.
func BuildScrubber(p Profile, needles Needles, opts ...Option) (*Scrubber, error) {
	if !p.Valid() {
		return nil, newError(CodeInvalid, "profile")
	}
	set, err := compileNeedles(needles)
	if err != nil {
		return nil, err
	}
	s := &Scrubber{profile: p, needles: append(Needles(nil), needles...), set: set,
		allow: func(platform.ToolID, string) bool { return false }}
	for _, o := range opts {
		o(s)
	}
	s.pool = &sync.Pool{New: func() any { return &scratch{} }}
	return s, nil
}

// With returns a new scrubber with the run-time needles added (4.1 point 4).
func (s *Scrubber) With(extra Needles) (*Scrubber, error) {
	all := append(append(Needles(nil), s.needles...), extra...)
	return BuildScrubber(s.profile, all, WithArgvAllow(s.allow))
}

// Profile is the scrubber's profile.
func (s *Scrubber) Profile() Profile { return s.profile }

// Scrub appends the scrubbed form of src to dst (append style; no allocation in the steady
// state when dst has room). The text is one stream: a block without its END line withholds the
// rest of src.
func (s *Scrubber) Scrub(dst, src []byte) []byte {
	if len(src) == 0 {
		return dst
	}
	sc, _ := s.pool.Get().(*scratch)
	sc.in, _ = sanitize(sc.in[:0], src, true)
	sc.macs.reset()
	e := stream{s: s, profile: s.profile, spans: sc.spans, out: sc.out, view: sc.view, hold: sc.hold, extra: sc.extra, outLine: sc.line, ctx: sc.ctx, macs: &sc.macs}
	dst, _ = e.process(dst, sc.in, 0, true)
	sc.spans, sc.out, sc.view, sc.hold, sc.extra = e.spans[:0], e.out[:0], e.view[:0], e.hold[:0], e.extra[:0]
	sc.line, sc.ctx = e.outLine[:0], e.ctx[:0]
	s.pool.Put(sc)
	return dst
}

// RefusedName is the name refusal of F-04c 3.1 point 4 (C-03's hook, O-F04-295).
func (s *Scrubber) RefusedName(name string) bool { return RefusedName(name) }
