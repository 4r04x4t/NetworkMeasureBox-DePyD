package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"nmb/internal/statefile"
	"nmb/internal/statefile/strictjson"
)

// Callers is a verb's allowed callers (F-04c 3.10.2, the Callers column, written out per row as
// O-F04-653 asks), checked against the components the peer's uid hosts (3.10.1: one uid per
// component process, System.ComponentOf).
type Callers struct {
	// Components lists the component codes allowed: "web" for the API, "storage" for C-08,
	// "config" for the configuration store, "priv" for the root component.
	Components []string
	// AnyComponent allows every NMB component (a uid that hosts at least one component).
	AnyComponent bool
	// NotSelf refuses the components this server's own process hosts ("components that do not
	// hold the store", "components in other processes").
	NotSelf bool
	// OwnSource requires args.source to be a component the peer hosts ("for their own source
	// only"; 3.10.1: the source a frame claims must be in the peer's set).
	OwnSource bool
}

// Spec is one row of spec/ipc/verbs.json as the transport needs it (the integrator generates the
// table; F-04.md 1.5 specgen).
type Spec struct {
	Name    string
	Callers Callers
	// MaxFrame is the row's max_frame (0: 64 KiB), for the request and its answer.
	MaxFrame int
	// AnswerTimeout is the row's answer_timeout_s (0: 2 s; O-F04-654).
	AnswerTimeout time.Duration
	// Stream: the answer is followed by events until the client closes (*.watch, log.follow).
	Stream bool
	// HoldsConnection: after a successful answer the connection is exempt from the idle rule
	// (speed.hold: the hold lasts until speed.release or until the connection closes; the column
	// holds_connection added by brief 3.11.3).
	HoldsConnection bool
}

func (s Spec) maxFrame() int {
	if s.MaxFrame == 0 {
		return DefaultMaxFrame
	}
	return s.MaxFrame
}

func (s Spec) answerTimeout() time.Duration {
	if s.AnswerTimeout == 0 {
		return DefaultAnswerTimeout
	}
	return s.AnswerTimeout
}

// ValidateSpecs refuses a table that the transport cannot serve safely: a name that is not a verb
// code or appears twice, a max_frame outside 64 KiB..1,536 KiB, an answer limit outside 1 s..3,600
// s (speccheck refuses the same rows, brief 3.11.3), a row with no caller, a caller that is not a
// component code, and a stream verb that holds its connection.
func ValidateSpecs(specs []Spec) error {
	seen := map[string]bool{}
	for _, s := range specs {
		if err := s.check(); err != nil {
			return fmt.Errorf("verb %q: %w", s.Name, err)
		}
		if seen[s.Name] {
			return fmt.Errorf("verb %q: listed twice", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

func (s Spec) check() error {
	switch {
	case !VerbCode(s.Name):
		return errors.New("not a verb code")
	case s.MaxFrame != 0 && (s.MaxFrame < DefaultMaxFrame || s.MaxFrame > MaxFrameLimit):
		return errors.New("max_frame outside 64 KiB..1,536 KiB")
	case s.AnswerTimeout != 0 && (s.AnswerTimeout < time.Second || s.AnswerTimeout > MaxAnswerTimeout):
		return errors.New("answer_timeout_s outside 1..3600")
	case !s.Callers.AnyComponent && len(s.Callers.Components) == 0:
		return errors.New("no caller")
	case s.Stream && s.HoldsConnection:
		return errors.New("a stream cannot hold its connection")
	}
	for _, c := range s.Callers.Components {
		if !statefile.ComponentCode(c) {
			return fmt.Errorf("caller %q is not a component code", c)
		}
	}
	return nil
}

// permits reports whether a peer that hosts comps may call the verb on a server whose process
// hosts self. A uid that hosts no component may call nothing.
func (c Callers) permits(comps, self []string) bool {
	if len(comps) == 0 {
		return false
	}
	if c.NotSelf {
		for _, p := range comps {
			if slices.Contains(self, p) {
				return false
			}
		}
	}
	if c.AnyComponent {
		return true
	}
	for _, p := range comps {
		if slices.Contains(c.Components, p) {
			return true
		}
	}
	return false
}

// ownSource checks args.source, the member of exactly that name, against the peer's components.
// The handler reads the same args with the same exact names (Request.Decode), so the source it
// sees is the one checked here: a member "Source" is not the source (encoding/json alone would
// take it, and replace "source" with it).
func ownSource(args json.RawMessage, comps []string) bool {
	var a struct {
		Source *string `json:"source"`
	}
	if err := strictjson.Decode(args, &a, strictjson.IgnoreUnknown); err != nil || a.Source == nil {
		return false
	}
	return slices.Contains(comps, *a.Source)
}

// readLimit is the read limit of a connection once its peer is known (O-F04-352): the largest
// max_frame among the verbs that peer may call, else 64 KiB.
func readLimit(specs []Spec, comps, self []string) int {
	limit := DefaultMaxFrame
	for _, s := range specs {
		if s.Callers.permits(comps, self) && s.maxFrame() > limit {
			limit = s.maxFrame()
		}
	}
	return limit
}
