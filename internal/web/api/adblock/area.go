//go:build !router

// Package adblock is the DNS blocker's area of the general build's web API (brief N-12 4.8,
// package N-12 slice a): adblock.get shows the blocker's state and today's counts; adblock.state
// switches blocking on or off. Owner only. nmbd holds no right: it formats what nmb-adblock says
// over its control socket, and nmb-adblock decides.
package adblock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteGet   = "adblock.get"
	RouteState = "adblock.state"
	base       = "/api/adblock"
	statePath  = base + "/state"
	auditEvent = "web_adblock_state_changed"
	maxBody    = 256
)

// Deps are the area's outside parts.
type Deps struct {
	Status   func(ctx context.Context) (json.RawMessage, error) // the blocker's status record
	SetState func(ctx context.Context, on bool) (bool, string, error)
	Audit    func(event string, names []string) // nil: none
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the blocker's area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.SetState == nil {
		return nil, errors.New("adblock area: status and set_state are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteState, Method: http.MethodPost, Pattern: statePath, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "state", Kind: server.KindEnum, Required: true, Enum: []string{"on", "off"}}}, Handler: a.serveState},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// View is what the page shows: no upstream address, no list URL, no client.
type View struct {
	State     string `json:"state"` // on, off, paused
	PausedTo  int64  `json:"paused_until_ts,omitempty"`
	Listening bool   `json:"listening"` // answering on the LAN (router mode)
	Code      string `json:"code,omitempty"`
	Today     Today  `json:"today"`
	SetSize   int    `json:"set_size"`
	Lists     int    `json:"lists_enabled"`
	Updating  bool   `json:"updating"`
}

// Today is the day's counts; Share is null without queries.
type Today struct {
	Queries uint64   `json:"queries"`
	Blocked uint64   `json:"blocked"`
	Share   *float64 `json:"blocked_share"`
	Since   int64    `json:"counted_since_ts"`
}

type record struct {
	View
	Listening *json.RawMessage `json:"listening"`
	Lists     []struct {
		Enabled bool `json:"enabled"`
	} `json:"lists"`
}

func (a *Area) serveGet(r *server.Request) server.Answer {
	raw, err := a.d.Status(r.Ctx)
	var rec record
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.State == "" || !word(rec.State) {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
	}
	v := rec.View
	v.Listening = rec.Listening != nil && string(*rec.Listening) != "null"
	for _, l := range rec.Lists {
		if l.Enabled {
			v.Lists++
		}
	}
	if !word(v.Code) {
		v.Code = ""
	}
	return server.Answer{Body: v}
}

func (a *Area) serveState(r *server.Request) server.Answer {
	on := r.Body.Str("state") == "on"
	ok, code, err := a.d.SetState(r.Ctx, on)
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
	case !ok:
		if !word(code) {
			code = "refused"
		}
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the DNS blocker refused", Issues: []server.Issue{{Field: "state", Code: code}}}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, []string{RouteState, r.Body.Str("state")})
	}
	return server.Answer{Body: map[string]bool{"applied": true}}
}

// word keeps a code to the code grammar (lower case, digits, "_"; at most 40 bytes).
func word(s string) bool {
	if s == "" || len(s) > 40 {
		return s == ""
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
