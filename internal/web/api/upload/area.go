//go:build !router

// Package upload is the web area of the collector upload client (package S-12a, brief S-13
// section 8): the owner reads and sets the collector.* settings, sees the last round's status
// and asks for a round now. The token is never answered: the page sees whether one is set, an
// empty field keeps it, clear_token removes it. share_diagnostics and allow_remote_control are
// refused in this form (not_available): nothing of them is built.
package upload

import (
	"errors"
	"net/http"

	"nmb/internal/collector/client"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet  = "collector.get"
	RouteSave = "collector.save"
	RouteSend = "collector.send"
	base      = "/api/collector"
	auditSave = "web_collector_saved"
	auditSend = "web_collector_sent"
	// CodeNotAvailable: the consent asked for is not built in this form.
	CodeNotAvailable = "not_available"
)

// Worker is the running client.
type Worker interface {
	Status() client.Status
	Wake()
	SendNow()
}

// Deps are the area's parts.
type Deps struct {
	Load   func() (client.Settings, error)
	Save   func(client.Settings) error
	Worker Worker
	BoxUID func() string
	Audit  func(event string, names []string) // nil: none
	// LogSink is the remote log sink's state (remotewire.Wire.State: off, ok, collector_no_logs,
	// remote_lost, ...); nil: not shown (package AUDIT-2).
	LogSink func() string
}

// Area is the collector area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Load == nil || d.Save == nil || d.Worker == nil || d.BoxUID == nil {
		return nil, errors.New("upload area: load, save, worker and box id are needed")
	}
	return &Area{d: d}, nil
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	body := []server.Field{
		{Name: "enabled", Kind: server.KindBool},
		{Name: "url", Kind: server.KindStr, Max: client.MaxURL},
		{Name: "token", Kind: server.KindStr, Max: client.MaxToken},
		{Name: "clear_token", Kind: server.KindBool},
		{Name: "case_id", Kind: server.KindStr, Max: client.MaxCaseID},
		{Name: "fingerprint", Kind: server.KindStr, Max: client.MaxPin},
		{Name: "interval_min", Kind: server.KindInt, Min: client.MinInterval, Max: client.MaxInterval},
		{Name: "share_diagnostics", Kind: server.KindBool},
		{Name: "allow_remote_control", Kind: server.KindBool},
	}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 2048, Body: body, Handler: a.serveSave},
		{ID: RouteSend, Method: http.MethodPost, Pattern: base + "/send", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Handler: a.serveSend},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// view is the settings as the page sees them: no token.
type view struct {
	Enabled     bool   `json:"enabled"`
	URL         string `json:"url"`
	TokenSet    bool   `json:"token_set"`
	CaseID      string `json:"case_id"`
	Fingerprint string `json:"fingerprint"`
	IntervalMin int64  `json:"interval_min"`
	Ready       bool   `json:"ready"`
	BoxID       bool   `json:"box_id"`
	// Ignored names the consents root's file asks for that this form does not act on.
	Ignored []string `json:"ignored"`
}

func (a *Area) answer() server.Answer {
	s, err := a.d.Load()
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the collector settings cannot be read or written"}}
	}
	v := view{Enabled: s.Enabled, URL: s.URL, TokenSet: s.Token != "", CaseID: s.CaseID, Fingerprint: s.Fingerprint,
		IntervalMin: s.IntervalMin, Ready: s.Ready(), BoxID: a.d.BoxUID() != "", Ignored: []string{}}
	if s.ShareDiagnostics && a.d.LogSink == nil {
		v.Ignored = append(v.Ignored, "share_diagnostics")
	}
	if s.AllowRemoteControl {
		v.Ignored = append(v.Ignored, "allow_remote_control")
	}
	body := map[string]any{"settings": v, "status": a.d.Worker.Status()}
	if a.d.LogSink != nil {
		body["logs"] = map[string]any{"state": a.d.LogSink()}
	}
	return server.Answer{Body: body}
}

func (a *Area) serveGet(*server.Request) server.Answer { return a.answer() }

func invalid(field, code string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the value is not taken",
		Issues: []server.Issue{{Field: field, Code: code}}}}
}

// merged is the saved settings with the request's members over them, each checked.
func merged(cur client.Settings, b server.Values) (client.Settings, server.Answer, bool) {
	for _, k := range []string{"share_diagnostics", "allow_remote_control"} {
		if b.Bool(k) {
			return cur, invalid(k, CodeNotAvailable), false
		}
	}
	s := cur
	if field := mergeText(&s, b); field != "" {
		return cur, invalid(field, server.CodeInvalid), false
	}
	if b.Has("enabled") {
		s.Enabled = b.Bool("enabled")
	}
	if b.Has("interval_min") {
		s.IntervalMin = b.Int("interval_min")
	}
	if b.Bool("clear_token") {
		s.Token = ""
	}
	s.ShareDiagnostics, s.AllowRemoteControl = false, false
	return s, server.Answer{}, true
}

// mergeText sets the sent text members over s; the name of the first invalid one ("" when all
// are valid). An empty token keeps the saved one.
func mergeText(s *client.Settings, b server.Values) string {
	if u := b.Str("url"); b.Has("url") && u != "" && !client.ValidURL(u) {
		return "url"
	}
	if t := b.Str("token"); t != "" && !client.ValidToken(t) {
		return "token"
	}
	if b.Has("case_id") && !client.ValidCaseID(b.Str("case_id")) {
		return "case_id"
	}
	if f := b.Str("fingerprint"); b.Has("fingerprint") && f != "" && !client.ValidFingerprint(f) {
		return "fingerprint"
	}
	if b.Has("url") {
		s.URL = b.Str("url")
	}
	if t := b.Str("token"); t != "" {
		s.Token = t
	}
	if b.Has("case_id") {
		s.CaseID = b.Str("case_id")
	}
	if b.Has("fingerprint") {
		s.Fingerprint = b.Str("fingerprint")
	}
	return ""
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	cur, err := a.d.Load()
	if err != nil {
		return a.answer()
	}
	s, refusal, ok := merged(cur, r.Body)
	if !ok {
		return refusal
	}
	if a.d.Save(s) != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the collector settings cannot be written"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSave, []string{RouteSave})
	}
	a.d.Worker.Wake()
	return a.answer()
}

func (a *Area) serveSend(*server.Request) server.Answer {
	s, err := a.d.Load()
	if err != nil {
		return a.answer()
	}
	if !s.Enabled || !s.Ready() {
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "the collector upload is off or not set up"}}
	}
	a.d.Worker.SendNow() // the round runs in the worker: it may take minutes
	if a.d.Audit != nil {
		a.d.Audit(auditSend, []string{RouteSend})
	}
	return a.answer()
}
