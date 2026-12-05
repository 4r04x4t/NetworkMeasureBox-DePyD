//go:build !router

package routerd

import (
	"context"
	"slices"
	"sync"

	"nmb/internal/ipc"
)

// VerbTermsNote is root's CLI telling the daemon that it changed an engine's terms (package
// LOGFIX, nmb-cli terms): the CLI writes the very records the web terms page writes, and the
// daemon logs the change in the same settings line as the page's, so both show in one journal.
// The event names start with cli_ (not web_) so the log says who changed the consent.
const VerbTermsNote = "terms.note"

// termsEvents are the events the verb accepts; any other is refused.
func termsEvents() []string {
	return []string{"cli_ookla_accept", "cli_ookla_withdraw", "cli_ookla_install", "cli_rtr_accept", "cli_rtr_withdraw", "cli_ooni_accept", "cli_ooni_withdraw"}
}

// TermsNote is the verb's args.
type TermsNote struct {
	Event string `json:"event"`
	Name  string `json:"name"` // the engine's version or service id, as the page logs it
}

// maxNoteName bounds the name.
const maxNoteName = 64

// termsVerbs: terms.note, root only.
func (dm *daemon) termsVerbs() []ipc.Verb {
	spec := ipc.Spec{Name: VerbTermsNote, Callers: ipc.Callers{Components: []string{RootComponent}}}
	return []ipc.Verb{{Spec: spec, Handle: func(_ context.Context, req *ipc.Request) (any, error) {
		var a TermsNote
		if req.Decode(&a) != nil || !slices.Contains(termsEvents(), a.Event) || !wordName(a.Name) {
			return nil, ipc.NewError(ipc.CodeInvalid, "not a terms event")
		}
		dm.notes.add(record{level: levelInfo, event: a.Event, msg: "terms changed by root's CLI", values: []kv{{"keys", a.Name}}})
		return struct{}{}, nil
	}}}
}

// wordName: letters, digits, dot, dash and underscore only, at most maxNoteName.
func wordName(s string) bool {
	if s == "" || len(s) > maxNoteName {
		return false
	}
	for _, r := range s {
		ok := r == '.' || r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return false
		}
	}
	return true
}

// noteQueue holds the CLI's lines until the loop writes them (the logger is the loop's).
type noteQueue struct {
	mu    sync.Mutex
	lines []record
}

func (q *noteQueue) add(r record) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.lines) < maxAudits {
		q.lines = append(q.lines, r)
	}
}

func (q *noteQueue) take() []record {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.lines
	q.lines = nil
	return out
}
