package spans

import "errors"

// Spec values of F-04c 3.5.4 and 3.5.5 (own_action.py@ad3758c:34-35,
// metrics.py@ad3758c:66-67). The spec file spec/events/own_action.json that
// will carry them is not on main yet; the caller passes them in Config.
const (
	GraceBeforeMS  int64 = 5_000
	GraceAfterMS   int64 = 120_000
	LegacyBeforeMS int64 = 180_000
	LegacyAfterMS  int64 = 30_000
)

// errConfig is returned by Config.Validate for a negative grace.
var errConfig = errors.New("spans: grace values must not be negative")

// Config holds the grace values Compute applies.
type Config struct {
	GraceBefore  int64
	GraceAfter   int64
	LegacyBefore int64
	LegacyAfter  int64
}

// DefaultConfig returns the spec values.
func DefaultConfig() Config {
	return Config{GraceBeforeMS, GraceAfterMS, LegacyBeforeMS, LegacyAfterMS}
}

// Validate refuses negative graces.
func (c Config) Validate() error {
	if c.GraceBefore < 0 || c.GraceAfter < 0 || c.LegacyBefore < 0 || c.LegacyAfter < 0 {
		return errConfig
	}
	return nil
}

// Row is one stored own-action window as the reader passes it in. The
// caller resolves the kind registry: MaxOpen is max_open(kind) in ms and
// Reaction is true for reaction kinds (failover_rebuild), which never count.
type Row struct {
	Start    int64
	End      int64
	Open     bool // end_ts is NULL
	MaxOpen  int64
	Reaction bool
}

// Boundary is the legacy stand-in boundary of 3.4.3: legacy events count
// only when ts < TS. Known false means no boundary was found (no window and
// no migration time), and every legacy event in the query range counts, as
// Python does (metrics.py@ad3758c:123).
type Boundary struct {
	TS    int64
	Known bool
}

// Compute returns the merged own-action windows overlapping [from, to]
// (brief 3.4.1): each non-reaction row as [start − GraceBefore, end +
// GraceAfter], an open row ending at min(to, start + MaxOpen), plus each
// legacy event ts before the boundary as [ts − LegacyBefore, ts +
// LegacyAfter]. The result is sorted, non-overlapping and not clamped to
// [from, to]. A legacy slice is passed only for a Python database.
func Compute(rows []Row, legacy []int64, b Boundary, from, to int64, cfg Config) (Spans, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if to < from {
		return Spans{}, nil
	}
	out := make([]Span, 0, len(rows)+len(legacy))
	for _, r := range rows {
		if s, ok := rowSpan(r, from, to, cfg); ok {
			out = append(out, s)
		}
	}
	for _, ts := range legacy {
		if s, ok := legacySpan(ts, b, from, to, cfg); ok {
			out = append(out, s)
		}
	}
	return Merge(out), nil
}

// rowSpan returns the span of one row, or false when it does not count.
func rowSpan(r Row, from, to int64, cfg Config) (Span, bool) {
	if r.Reaction || r.MaxOpen < 0 || r.Start > addSat(to, cfg.GraceBefore) {
		return Span{}, false
	}
	end := r.End
	if r.Open {
		end = min(to, addSat(r.Start, r.MaxOpen))
	}
	if end < r.Start {
		if !r.Open {
			return Span{}, false // a stored end before the start is invalid
		}
		end = r.Start // open window begun within GraceBefore after to
	}
	if end < subSat(from, cfg.GraceAfter) {
		return Span{}, false
	}
	return Span{subSat(r.Start, cfg.GraceBefore), addSat(end, cfg.GraceAfter)}, true
}

// legacySpan returns the stand-in span of a legacy event, or false.
func legacySpan(ts int64, b Boundary, from, to int64, cfg Config) (Span, bool) {
	if b.Known && ts >= b.TS {
		return Span{}, false
	}
	if ts < subSat(from, cfg.LegacyAfter) || ts > addSat(to, cfg.LegacyBefore) {
		return Span{}, false
	}
	return Span{subSat(ts, cfg.LegacyBefore), addSat(ts, cfg.LegacyAfter)}, true
}
