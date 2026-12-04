//go:build !router

// Package adblock is the DNS blocker's area of the general build's web API (brief N-12 4.8,
// packages N-12 a and b): adblock.get shows the blocker's state, today's counts, the lists and
// the owner's rules; adblock.state switches blocking on or off; adblock.pause pauses it for some
// minutes; adblock.update downloads the enabled lists now; adblock.lists enables or disables a
// preset; adblock.rules adds or removes an allow or deny name. Owner only. nmbd holds no right: it formats what nmb-adblock says
// over its control socket, and nmb-adblock decides.
package adblock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteGet    = "adblock.get"
	RouteState  = "adblock.state"
	RoutePause  = "adblock.pause"
	RouteUpd    = "adblock.update"
	RouteLists  = "adblock.lists"
	RouteRules  = "adblock.rules"
	RouteQPS    = "adblock.client_qps"
	RouteRecs   = "adblock.records"      // G4a: local DNS records
	RouteStats  = "adblock.stats"        // G4b: query statistics
	RouteAct    = "adblock.lists_active" // G4c: an enabled list switched on or off, kept
	RouteLog    = "adblock.querylog"     // ADB-LISTS: the last queries
	RouteLogSet = "adblock.querylog_set" // ADB-LISTS: the query log on or off
	maxMinutes  = 1440
	base        = "/api/adblock"
	statePath   = base + "/state"
	auditEvent  = "web_adblock_state_changed"
	maxBody     = 256
	// maxRuleBody fits a 254-byte name or a 150-byte pattern with every byte escaped.
	maxRuleBody = 512
	// maxRecordBody fits a 254-byte name, an IPv6 address and the JSON around them (G4a).
	maxRecordBody = 512
)

// Deps are the area's outside parts.
type Deps struct {
	Status   func(ctx context.Context) (json.RawMessage, error) // the blocker's status record
	SetState func(ctx context.Context, on bool) (bool, string, error)
	Do       func(ctx context.Context, a Action) (bool, string, error)       // nil: the slice-b routes answer unavailable
	Audit    func(event string, names []string)                              // nil: none
	Stats    func(ctx context.Context) (json.RawMessage, error)              // the query statistics; nil: unavailable (G4b)
	QueryLog func(ctx context.Context, f LogFilter) (json.RawMessage, error) // the query log's entries; nil: unavailable (ADB-LISTS)
}

// Action is one of the blocker's verbs with its members (ctlproto.Request's).
type Action struct {
	Verb    string
	Seconds int
	Preset  string
	Enabled *bool
	Kind    string
	Name    string
	QPS     int    // client_qps.set (SEC-FLOOD)
	Addr    string // records.set (G4a)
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
		{ID: RoutePause, Method: http.MethodPost, Pattern: base + "/pause", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "minutes", Kind: server.KindInt, Required: true, Min: 1, Max: maxMinutes}}, Handler: a.servePause},
		{ID: RouteQPS, Method: http.MethodPost, Pattern: base + "/client_qps", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "qps", Kind: server.KindInt, Required: true, Min: 10, Max: 100000}}, Handler: a.serveQPS},
		{ID: RouteUpd, Method: http.MethodPost, Pattern: base + "/update", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Handler: a.serveUpdate},
		{ID: RouteLists, Method: http.MethodPost, Pattern: base + "/lists", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "preset", Kind: server.KindStr, Required: true, Min: 1, Max: 32, Check: id},
				{Name: "enabled", Kind: server.KindBool, Required: true}}, Handler: a.serveLists},
		{ID: RouteRules, Method: http.MethodPost, Pattern: base + "/rules", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxRuleBody,
			Body: []server.Field{{Name: "kind", Kind: server.KindEnum, Required: true, Enum: []string{"allow", "deny", "allow_regex", "deny_regex"}},
				{Name: "name", Kind: server.KindStr, Required: true, Min: 1, Max: 254},
				{Name: "enabled", Kind: server.KindBool, Required: true}}, Handler: a.serveRules},
		{ID: RouteRecs, Method: http.MethodPost, Pattern: base + "/records", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxRecordBody,
			Body: []server.Field{{Name: "name", Kind: server.KindStr, Required: true, Min: 1, Max: 254},
				{Name: "addr", Kind: server.KindStr, Required: true, Min: 2, Max: 45},
				{Name: "enabled", Kind: server.KindBool, Required: true}}, Handler: a.serveRecords},
		{ID: RouteAct, Method: http.MethodPost, Pattern: base + "/lists/active", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "preset", Kind: server.KindStr, Required: true, Min: 1, Max: 32, Check: id},
				{Name: "enabled", Kind: server.KindBool, Required: true}}, Handler: a.serveActive},
		{ID: RouteStats, Method: http.MethodGet, Pattern: base + "/stats", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStats},
		{ID: RouteLog, Method: http.MethodGet, Pattern: base + "/querylog", Role: server.RoleOwner, Rate: server.RateRead,
			Query: []server.Field{{Name: "client", Kind: server.KindStr, Max: 45}, {Name: "q", Kind: server.KindStr, Max: maxFilter}}, Handler: a.serveQueryLog},
		{ID: RouteLogSet, Method: http.MethodPost, Pattern: base + "/querylog", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "enabled", Kind: server.KindBool, Required: true}}, Handler: a.serveLogSwitch},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// View is what the page shows: no upstream address, no list URL, no client.
type View struct {
	State     string   `json:"state"` // on, off, paused
	PausedTo  int64    `json:"paused_until_ts,omitempty"`
	Listening bool     `json:"listening"` // answering on the LAN (router mode)
	Code      string   `json:"code,omitempty"`
	Today     Today    `json:"today"`
	SetSize   int      `json:"set_size"`
	Lists     int      `json:"lists_enabled"`
	Updating  bool     `json:"updating"`
	Presets   []List   `json:"lists"`
	Allow     []string `json:"allow"`
	Deny      []string `json:"deny"`
	Records   []Record `json:"records"`
	AllowRx   []string `json:"allow_regex"`
	DenyRx    []string `json:"deny_regex"`
	QueryLog  bool     `json:"query_log"` // the blocker keeps the last queries in memory
}

// List is one preset as the page shows it: no URL.
type List struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Licence string `json:"licence"`
	Terms   string `json:"terms"`
	Enabled bool   `json:"enabled"`
	Active  bool   `json:"active"` // enabled and in use; false: switched off, kept (G4c)
	Result  string `json:"result,omitempty"`
	Names   int    `json:"names"`
	LastOK  int64  `json:"last_ok_ts,omitempty"`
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
	Lists     []List           `json:"lists"`
}

func (a *Area) serveGet(r *server.Request) server.Answer {
	raw, err := a.d.Status(r.Ctx)
	var rec record
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.State == "" || !word(rec.State) {
		return unavailable()
	}
	v := rec.View
	v.Listening = rec.Listening != nil && string(*rec.Listening) != "null"
	v.Presets = []List{}
	for _, l := range rec.Lists {
		if !id(l.ID) || !word(l.Terms) || !word(l.Result) {
			continue
		}
		l.Active = l.Active && l.Enabled
		v.Presets = append(v.Presets, l)
		if l.Active {
			v.Lists++
		}
	}
	if !word(v.Code) {
		v.Code = ""
	}
	v.Allow, v.Deny = names(v.Allow), names(v.Deny)
	v.Records = recordsOf(v.Records)
	v.AllowRx, v.DenyRx = patterns(v.AllowRx), patterns(v.DenyRx)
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

func (a *Area) do(r *server.Request, act Action, field, route, what string) server.Answer {
	if a.d.Do == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
	}
	ok, code, err := a.d.Do(r.Ctx, act)
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
	case code == "busy":
		return server.Answer{Err: &server.Error{Code: "busy", Detail: "a download is running"}}
	case !ok:
		if !word(code) || code == "" {
			code = "refused"
		}
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the DNS blocker refused", Issues: []server.Issue{{Field: field, Code: code}}}}
	}
	if a.d.Audit != nil {
		a.d.Audit("web_"+strings.ReplaceAll(route, ".", "_"), []string{route, what})
	}
	return server.Answer{Body: map[string]bool{"applied": true}}
}

func (a *Area) servePause(r *server.Request) server.Answer {
	m := r.Body.Int("minutes")
	return a.do(r, Action{Verb: "pause", Seconds: int(m) * 60}, "minutes", RoutePause, strconv.FormatInt(m, 10))
}

// serveQPS sets the blocker's query rate per client (package SEC-FLOOD).
func (a *Area) serveQPS(r *server.Request) server.Answer {
	q := r.Body.Int("qps")
	return a.do(r, Action{Verb: "client_qps.set", QPS: int(q)}, "qps", RouteQPS, strconv.FormatInt(q, 10))
}

func (a *Area) serveUpdate(r *server.Request) server.Answer {
	return a.do(r, Action{Verb: "update"}, "", RouteUpd, "")
}

func (a *Area) serveLists(r *server.Request) server.Answer {
	on := r.Body.Bool("enabled")
	return a.do(r, Action{Verb: "lists.set", Preset: r.Body.Str("preset"), Enabled: &on}, "preset", RouteLists, r.Body.Str("preset"))
}

// serveRules: the audit keeps the kind only; the name is the owner's browsing.
func (a *Area) serveRules(r *server.Request) server.Answer {
	on := r.Body.Bool("enabled")
	return a.do(r, Action{Verb: "rules.set", Kind: r.Body.Str("kind"), Name: r.Body.Str("name"), Enabled: &on}, "name", RouteRules, r.Body.Str("kind"))
}

// id is a preset id: lower case letters and digits, 1..32.
func id(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// names keeps the rule names to the DNS name characters, at most 500.
func names(in []string) []string {
	out := []string{}
	for _, n := range in {
		if len(out) < 500 && n != "" && len(n) <= 253 && strings.Trim(n, "abcdefghijklmnopqrstuvwxyz0123456789-_.") == "" {
			out = append(out, n)
		}
	}
	return out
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
