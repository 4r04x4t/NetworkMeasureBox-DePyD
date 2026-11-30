package log

import (
	"context"
	"errors"
	"time"

	"nmb/internal/ipc"
)

// The log verbs of a component's socket (F-04c 3.10.2). The socket names the component
// (O-F04-328): a process that hosts several components serves one socket and one set of verbs
// per component; "*" is the API's loop over every component's socket.
const (
	VerbTail   = "log.tail"
	VerbFollow = "log.follow"
	VerbLevel  = "log.level"
	VerbPurge  = "log.purge"
)

// VerbSpecs are the rows of spec/ipc/verbs.json for the log verbs as F-04c 3.10.2 gives them: the
// API (web) for tail, follow and level; C-08 (storage) for purge. The integrator generates the
// table; P-10 passes its rows to Verbs.
func VerbSpecs() []ipc.Spec {
	return []ipc.Spec{
		{Name: VerbTail, Callers: ipc.Callers{Components: []string{"web"}}},
		{Name: VerbFollow, Callers: ipc.Callers{Components: []string{"web"}}, Stream: true},
		{Name: VerbLevel, Callers: ipc.Callers{Components: []string{"web"}}},
		{Name: VerbPurge, Callers: ipc.Callers{Components: []string{"storage"}}},
	}
}

// Verbs binds the log verbs of this component to the table's rows (a row that is missing is not
// served).
func (l *Logger) Verbs(specs []ipc.Spec) []ipc.Verb {
	var out []ipc.Verb
	for _, s := range specs {
		switch s.Name {
		case VerbTail:
			out = append(out, ipc.Verb{Spec: s, Handle: l.handleTail})
		case VerbFollow:
			s.Stream = true
			out = append(out, ipc.Verb{Spec: s, HandleStream: l.handleFollow})
		case VerbLevel:
			out = append(out, ipc.Verb{Spec: s, Handle: l.handleLevel})
		case VerbPurge:
			out = append(out, ipc.Verb{Spec: s, Handle: l.handlePurge})
		}
	}
	return out
}

// tailArgs are the filters of log.tail and log.follow (F-04c 3.6.4).
type tailArgs struct {
	Level *string `json:"level"`
	Comp  *string `json:"comp"`
	Sub   *string `json:"sub"`
	Q     *string `json:"q"`
	Limit *int    `json:"limit"`
	After *Cursor `json:"after"`
}

func invalid(field, code, detail string) error {
	e := ipc.NewError(ipc.CodeInvalid, detail)
	e.Issues = []ipc.Issue{{Field: field, Code: code, Key: ipc.KeyPrefix + string(ipc.CodeInvalid)}}
	return e
}

// filter checks the arguments by type, length and allowed values.
func (a tailArgs) filter() (Filter, error) {
	var f Filter
	if a.Level != nil {
		l, ok := ParseLevel(*a.Level)
		if !ok {
			return f, invalid("level", "invalid", "level is not a log level")
		}
		f.MinLevel, f.LevelSet = l, true
	}
	var err error
	if f.Comp, err = prefixArg("comp", a.Comp); err != nil {
		return f, err
	}
	if f.Sub, err = prefixArg("sub", a.Sub); err != nil {
		return f, err
	}
	if a.Q != nil && len(*a.Q) > QMax {
		return f, invalid("q", "range", "q is longer than 200 bytes")
	}
	if a.Q != nil {
		f.Q = *a.Q
	}
	if a.Limit != nil && (*a.Limit < 1 || *a.Limit > TailLimitMax) {
		return f, invalid("limit", "range", "limit is not 1..2000")
	}
	if a.Limit != nil {
		f.Limit = *a.Limit
	}
	if a.After != nil && !cursorOK(*a.After) {
		return f, invalid("after", "invalid", "after is not a cursor")
	}
	f.After = a.After
	return f, nil
}

// prefixArg is a comp or sub prefix: empty, or a code of the key grammar.
func prefixArg(name string, v *string) (string, error) {
	if v == nil {
		return "", nil
	}
	if *v != "" && !keyOK(*v) {
		return "", invalid(name, "invalid", name+" is not a code prefix")
	}
	return *v, nil
}

func cursorOK(c Cursor) bool {
	return bootOK(c.Boot) && c.PID >= 0 && c.Seq >= 0 && c.Seq <= maxSafeInt
}

func (l *Logger) handleTail(_ context.Context, req *ipc.Request) (any, error) {
	var a tailArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	f, err := a.filter()
	if err != nil {
		return nil, err
	}
	return l.st.core.Tail(f), nil
}

func (l *Logger) handleFollow(ctx context.Context, req *ipc.Request, s *ipc.Stream) error {
	var a tailArgs
	if err := req.Decode(&a); err != nil {
		return err
	}
	f, err := a.filter()
	if err != nil {
		return err
	}
	first := true
	return l.st.core.Follow(ctx, f, func(p Page) error {
		if first {
			first = false
			return s.Open(p)
		}
		return s.Send(p)
	})
}

type levelArgs struct {
	Level string `json:"level"`
	TTLS  *int64 `json:"ttl_s"`
	By    string `json:"by"`
}

// check validates log.level's args by type and allowed values: by before anything else, never
// echoed; ttl_s 0 (info and above) or 60..86400, else def (debug_ttl_min).
func (a levelArgs) check(def time.Duration) (Level, time.Duration, error) {
	if !byOK(a.By) {
		return 0, 0, invalid("by", "invalid", "by is not an actor")
	}
	lvl, ok := ParseLevel(a.Level)
	if !ok {
		return 0, 0, invalid("level", "invalid", "level is not a log level")
	}
	if a.TTLS == nil {
		return lvl, def, nil
	}
	if CheckTTL(lvl, *a.TTLS) != nil {
		return 0, 0, invalid("ttl_s", "range", "ttl_s is not 0 (info and above) or 60..86400")
	}
	return lvl, time.Duration(*a.TTLS) * time.Second, nil
}

type levelAnswer struct {
	Level   string `json:"level"`
	UntilTS *int64 `json:"until_ts,omitempty"`
}

// handleLevel serves log.level: by is checked before anything else and a refused value is never
// echoed (O-F04-037); ttl_s is 0 (info and above) or 60..86400, the default debug_ttl_min.
func (l *Logger) handleLevel(_ context.Context, req *ipc.Request) (any, error) {
	var a levelArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	lvl, ttl, err := a.check(l.st.core.settings.Load().defaultTTL())
	if err != nil {
		return nil, err
	}
	s, err := l.SetLevel(lvl, ttl, a.By)
	if errors.Is(err, ErrRange) {
		return nil, invalid("ttl_s", "range", "ttl_s is not 0 (info and above) or 60..86400")
	}
	if err != nil {
		return nil, invalid("by", "invalid", "by is not an actor")
	}
	ans := levelAnswer{Level: s.Level.String()}
	if s.HasUntil {
		ans.UntilTS = &s.UntilTS
	}
	return ans, nil
}

// SetLevel changes the component's level at run time (REQ-PP-0152) for ttl (0: until the process
// restarts, info and above only); after ttl it returns to the configured level by itself.
func (l *Logger) SetLevel(lvl Level, ttl time.Duration, by string) (LevelState, error) {
	return l.st.level.set(lvl, ttl, by)
}

// LevelInForce is the level and its end for the component's status record (F-04c 3.10.4).
func (l *Logger) LevelInForce() (level string, untilTS int64, hasUntil bool) {
	s := l.st.level.state()
	return s.Level.String(), s.UntilTS, s.HasUntil
}

type purgeArgs struct {
	Scope string `json:"scope"`
}

type purgeAnswer struct {
	Cleared []Cleared `json:"cleared"`
}

func (l *Logger) handlePurge(_ context.Context, req *ipc.Request) (any, error) {
	var a purgeArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	out, err := l.Purge(a.Scope)
	if err != nil {
		return nil, invalid("scope", "invalid", "scope is not all, rotated or oversized")
	}
	return purgeAnswer{Cleared: out}, nil
}
