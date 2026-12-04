//go:build !router

// Package crashes is the crash reports area of the general build's web API (package RESET;
// Python nmb/report/crash_trap.py, /api/dev/crashes and /api/dev/crashes/clear). nmbd keeps a
// bounded list of the crashes it found at its start (the run before's trace that the daemon's
// crash file caught, routerd crashfile.go): when it was found, the program, the version that
// found it and the first lines of the trace, masked by the redact package before they are kept.
// Owner only; Clear is audited. Nothing of the list is ever sent anywhere by the box.
package crashes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"nmb/internal/web/server"
)

// Route ids, bounds and the audit event.
const (
	RouteList  = "crashes.list"
	RouteClear = "crashes.clear"
	base       = "/api/crashes"
	auditClear = "web_crashes_cleared"
	// MaxEntries is how many crashes are kept (the oldest goes); MaxLines and MaxBytes bound the
	// kept head of one trace; MaxFile bounds the list's file.
	MaxEntries = 10
	MaxLines   = 24
	MaxBytes   = 2048
	MaxFile    = 64 << 10
	maxProgram = 32
	maxVersion = 64
	idBytes    = 8
)

// Entry is one crash.
type Entry struct {
	ID      string `json:"id"`       // the first bytes of the trace's sha256, hex: the same trace is kept once
	Found   int64  `json:"found_ts"` // Unix seconds of the start that found it
	Program string `json:"program"`
	Version string `json:"version,omitempty"` // the version that found it; absent when unknown
	Head    string `json:"head"`              // the first lines of the trace, masked
	Bytes   int    `json:"bytes"`             // the whole trace's length
}

// Files is the list's one file (Read: nil, nil when there is none).
type Files interface {
	Read() ([]byte, error)
	Write([]byte) error
	Remove() error
}

// Trace is a crash found at a start, raw.
type Trace struct {
	Program, Version string
	Found            int64
	Text             []byte
}

// Head is the first MaxLines lines of text, at most MaxBytes, cut at a line end, masked by scrub
// (which must mask the whole text it is given: the cut comes first, so no secret is cut in two
// after masking).
func Head(text []byte, scrub func(string) string) string {
	lines := strings.SplitN(string(text[:min(len(text), MaxBytes)]), "\n", MaxLines+1)
	if len(lines) > MaxLines || len(text) > MaxBytes {
		lines = lines[:len(lines)-1]
	}
	return scrub(strings.Join(lines, "\n"))
}

// Parse reads the list; a file that is not a list of at most MaxEntries is an error.
func Parse(b []byte) ([]Entry, error) {
	if len(b) == 0 {
		return []Entry{}, nil
	}
	if len(b) > MaxFile {
		return nil, errFile
	}
	var l []Entry
	if err := json.Unmarshal(b, &l); err != nil || len(l) > MaxEntries {
		return nil, errFile
	}
	return l, nil
}

var errFile = errors.New("crashes: the list file is not a list of crashes")

// Add puts t at the head of the list unless the same trace is there; the oldest beyond
// MaxEntries goes. It reports whether the list changed.
func Add(l []Entry, t Trace, scrub func(string) string) ([]Entry, bool) {
	if len(t.Text) == 0 || scrub == nil {
		return l, false
	}
	sum := sha256.Sum256(t.Text)
	id := hex.EncodeToString(sum[:idBytes])
	for _, e := range l {
		if e.ID == id {
			return l, false
		}
	}
	e := Entry{ID: id, Found: t.Found, Program: clip(t.Program, maxProgram), Version: clip(t.Version, maxVersion),
		Head: Head(t.Text, scrub), Bytes: len(t.Text)}
	out := append([]Entry{e}, l...)
	return out[:min(len(out), MaxEntries)], true
}

func clip(s string, n int) string { return s[:min(len(s), n)] }

// Deps are the area's outside parts.
type Deps struct {
	Files Files
	Audit func(event string, names []string) // nil: none
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the crash reports area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Files == nil {
		return nil, errors.New("crashes area: the list file is needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteList, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveList},
		{ID: RouteClear, Method: http.MethodPost, Pattern: base + "/clear", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64,
			Body: []server.Field{{Name: "confirm", Kind: server.KindEnum, Enum: []string{"YES"}, Required: true}}, Handler: a.serveClear},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the crash list cannot be read"}}
}

func (a *Area) serveList(*server.Request) server.Answer {
	b, err := a.d.Files.Read()
	if err != nil {
		return unavailable()
	}
	l, err := Parse(b)
	if err != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string]any{"max": MaxEntries, "crashes": l}}
}

func (a *Area) serveClear(*server.Request) server.Answer {
	if a.d.Files.Remove() != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the crash list cannot be removed"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditClear, []string{RouteClear})
	}
	return server.Answer{Body: map[string]any{"max": MaxEntries, "crashes": []Entry{}}}
}
