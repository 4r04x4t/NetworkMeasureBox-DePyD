//go:build !router

// Package devlog is the owner's developer log area of the general build (brief C-03c, the
// Python version's developer log): the run-time level of each service, the newest lines of each
// service's in-memory ring (scrubbed when written), and a diagnostics bundle. Owner only. nmbd
// holds no right: each service answers log.get, log.level and log.tail on its own control
// socket, and a level is never saved in the settings.
package devlog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteLevels       = "dev.log.levels"
	RouteLevel        = "dev.log.level"
	RouteLogs         = "dev.logs"
	RouteLogsDownload = "dev.logs.download"
	RouteLogsRaw      = "dev.logs.raw"
	RoutePurge        = "dev.logs.purge"
	RouteDiag         = "dev.diagnostics"
	RouteDiagBundle   = "dev.diagnostics.bundle"
	auditLevel        = "web_log_level_changed"
	auditPurge        = "web_logs_purged"
	maxBody           = 512
	perService        = 300
	diagLines         = 100
)

// Source is one service's log over its control socket.
type Source struct {
	Name  string
	Trace bool
	// Call sends one log verb; the answer is the State (get, level) or the Page (tail).
	Get   func(ctx context.Context) (svclog.State, error)
	Level func(ctx context.Context, level string, minutes, max int) (svclog.State, error)
	Tail  func(ctx context.Context, minLevel, q string, limit int) (obslog.Page, error)
	Purge func(ctx context.Context) ([]obslog.Cleared, error)
}

// Deps are the area's outside parts.
type Deps struct {
	Sources []Source
	// MaxMinutes is [logging] debug_ttl_min now.
	MaxMinutes func() int
	// Facts is the diagnostics' head: versions and service facts, never a secret.
	Facts func(ctx context.Context) map[string]any
	// Settings are the box's settings for the diagnostics, secrets already cut (package
	// SMALLGAPS b); Services the state of each service. Either may be nil.
	Settings func(ctx context.Context) any
	Services func(ctx context.Context) any
	Audit    func(event string, names []string)
	Now      func() time.Time
	// MD are the Markdown diagnostics' own parts and scrubber (package MISCGAPS c).
	MD MDParts
	// LLM makes the AI summary (package LLMB); fresh runs the active probes. nil: no route.
	LLM func(ctx context.Context, fresh bool) (string, error)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the developer log area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if len(d.Sources) == 0 || d.MaxMinutes == nil || d.Now == nil {
		return nil, errors.New("devlog area: sources, max minutes and a clock are needed")
	}
	return &Area{d: d}, nil
}

func (a *Area) names() []string {
	out := make([]string, 0, len(a.d.Sources))
	for _, s := range a.d.Sources {
		out = append(out, s.Name)
	}
	return out
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	lv := []string{"all", "trace", "debug", "info", "warn", "error"}
	comps := append([]string{"all"}, a.names()...)
	logQuery := []server.Field{{Name: "level", Kind: server.KindEnum, Enum: lv},
		{Name: "component", Kind: server.KindEnum, Enum: comps},
		{Name: "q", Kind: server.KindStr, Max: svclog.QMax}}
	dlQuery := append(slices.Clone(logQuery), server.Field{Name: "format", Kind: server.KindEnum, Enum: []string{"text", "jsonl"}})
	for _, rt := range []server.Route{
		{ID: RouteLevels, Method: http.MethodGet, Pattern: "/api/dev/log-levels", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveLevels},
		{ID: RouteLevel, Method: http.MethodPost, Pattern: "/api/dev/log-level", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "component", Kind: server.KindEnum, Required: true, Enum: a.names()},
				{Name: "level", Kind: server.KindEnum, Required: true, Enum: []string{"trace", "debug", "info", "warn", "error"}},
				{Name: "minutes", Kind: server.KindInt, Required: true, Min: 0, Max: svclog.TTLMinMax}}, Handler: a.serveLevel},
		{ID: RouteLogs, Method: http.MethodGet, Pattern: "/api/dev/logs", Role: server.RoleOwner, Rate: server.RateRead,
			Query: logQuery, Handler: a.serveLogs},
		{ID: RouteLogsDownload, Method: http.MethodGet, Pattern: "/api/dev/logs/download", Role: server.RoleOwner, Rate: server.RateAction,
			Query: dlQuery, Handler: a.serveLogsDownload},
		{ID: RouteLogsRaw, Method: http.MethodGet, Pattern: "/api/dev/logs/raw", Role: server.RoleOwner, Rate: server.RateRead,
			Query: logQuery, Handler: a.serveLogsRaw},
		{ID: RoutePurge, Method: http.MethodPost, Pattern: "/api/dev/logs/purge", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 256,
			Body: []server.Field{{Name: "confirm", Kind: server.KindEnum, Required: true, Enum: []string{"PURGE"}},
				{Name: "component", Kind: server.KindEnum, Enum: comps}}, Handler: a.servePurge},
		{ID: RouteDiag, Method: http.MethodGet, Pattern: "/api/dev/diagnostics", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveDiag},
		{ID: RouteDiagMD, Method: http.MethodGet, Pattern: "/api/dev/diagnostics.md", Role: server.RoleOwner, Rate: server.RateAction, Handler: a.serveDiagMD},
		{ID: RouteDiagBundle, Method: http.MethodGet, Pattern: "/api/dev/diagnostics.tar.gz", Role: server.RoleOwner, Rate: server.RateAction, Handler: a.serveDiagBundle},
		{ID: RouteLLM, Method: http.MethodGet, Pattern: "/api/dev/llm.md", Role: server.RoleOwner, Rate: server.RateAction,
			Query: []server.Field{{Name: "fresh", Kind: server.KindEnum, Enum: []string{"0", "1"}}}, Handler: a.serveLLM},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// Level is one row of the levels list: the state, or unavailable.
type Level struct {
	svclog.State
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

func (a *Area) levels(ctx context.Context) []Level {
	out := make([]Level, 0, len(a.d.Sources))
	for _, s := range a.d.Sources {
		row := Level{Name: s.Name, State: svclog.State{Trace: s.Trace}}
		if s.Get != nil {
			if st, err := s.Get(ctx); err == nil {
				row.State, row.Available = st, true
			}
		}
		out = append(out, row)
	}
	return out
}

func (a *Area) serveLevels(r *server.Request) server.Answer {
	return server.Answer{Body: map[string]any{"services": a.levels(r.Ctx), "max_minutes": a.d.MaxMinutes()}}
}

func (a *Area) source(name string) (Source, bool) {
	i := slices.IndexFunc(a.d.Sources, func(s Source) bool { return s.Name == name })
	if i < 0 {
		return Source{}, false
	}
	return a.d.Sources[i], true
}

func (a *Area) serveLevel(r *server.Request) server.Answer {
	s, ok := a.source(r.Body.Str("component"))
	lvl, min, max := r.Body.Str("level"), int(r.Body.Int("minutes")), a.d.MaxMinutes()
	if !ok || s.Level == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the service has no run-time level"}}
	}
	if lvl == "trace" && !s.Trace || min > max {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "level or minutes not allowed"}}
	}
	st, err := s.Level(r.Ctx, lvl, min, max)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the service refused the level"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditLevel, []string{s.Name, st.Level})
	}
	return server.Answer{Body: Level{State: st, Name: s.Name, Available: true}}
}

// Line is one log line with its service.
type Line struct {
	Service string          `json:"service"`
	Record  json.RawMessage `json:"record"`
	ts      string
}

func (a *Area) gather(ctx context.Context, comp, minLevel, q string, limit int) ([]Line, []string) {
	var lines []Line
	var missing []string
	for _, s := range a.d.Sources {
		if comp != "" && comp != "all" && comp != s.Name {
			continue
		}
		if s.Tail == nil {
			missing = append(missing, s.Name)
			continue
		}
		pg, err := s.Tail(ctx, minLevel, q, limit)
		if err != nil {
			missing = append(missing, s.Name)
			continue
		}
		for _, rec := range pg.Records {
			var h struct {
				TS string `json:"time"`
			}
			_ = json.Unmarshal(rec, &h)
			lines = append(lines, Line{Service: s.Name, Record: rec, ts: h.TS})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ts < lines[j].ts })
	if lines == nil {
		lines = []Line{}
	}
	if missing == nil {
		missing = []string{}
	}
	return lines, missing
}

func (a *Area) serveLogs(r *server.Request) server.Answer {
	lines, missing := a.gather(r.Ctx, r.Query.Str("component"), r.Query.Str("level"), r.Query.Str("q"), perService)
	return server.Answer{Body: map[string]any{"lines": lines, "unavailable": missing}}
}

func (a *Area) diagBody(ctx context.Context) map[string]any {
	lines, missing := a.gather(ctx, "", "warn", "", diagLines)
	facts := map[string]any{}
	if a.d.Facts != nil {
		facts = a.d.Facts(ctx)
	}
	body := map[string]any{"generated": a.d.Now().UTC().Format(time.RFC3339),
		"facts": facts, "levels": a.levels(ctx), "warnings": lines, "unavailable": missing}
	for key, part := range map[string]func(context.Context) any{"settings": a.d.Settings, "services": a.d.Services} {
		if part != nil {
			body[key] = part(ctx)
		}
	}
	return body
}

// serveDiag is the diagnostics bundle: facts, levels, the settings without secrets, the
// services' states and the newest warn and error lines. Every
// line was scrubbed when written (tokens, keys, PSKs, MAC addresses, chat ids never reach it).
func (a *Area) serveDiag(r *server.Request) server.Answer {
	return server.Answer{Body: a.diagBody(r.Ctx)}
}
