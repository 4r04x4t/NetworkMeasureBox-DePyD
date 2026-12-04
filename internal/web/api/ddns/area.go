//go:build !router

// Package ddns is the web area of the dynamic DNS updater (brief GAPS 2): the owner reads and
// sets the duckdns.* settings and asks for an update now. The token is never answered: the page
// sees whether one is set, an empty field keeps it, and clear_token removes it.
package ddns

import (
	"context"
	"errors"
	"net/http"

	dd "nmb/internal/dyndns"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet    = "dyndns.get"
	RouteSave   = "dyndns.save"
	RouteUpdate = "dyndns.update"
	base        = "/api/dyndns"
	auditSave   = "web_dyndns_saved"
)

// Updater is the running updater.
type Updater interface {
	Status() dd.Status
	Wake()
	Once(ctx context.Context, s dd.Settings) dd.Status
}

// Deps are the area's parts.
type Deps struct {
	// Load is the effective settings (root's [duckdns] with the page's values over them).
	Load func() (dd.Settings, error)
	// Save keeps the page's values (never root's file).
	Save    func(dd.Settings) error
	Updater Updater
	Audit   func(event string, names []string) // nil: none
}

// Area is the dynamic DNS area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Load == nil || d.Save == nil || d.Updater == nil {
		return nil, errors.New("dyndns area: load, save and updater are needed")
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
		{Name: "provider", Kind: server.KindEnum, Enum: []string{dd.ProviderDuckDNS, dd.ProviderDynv6}},
		{Name: "domain", Kind: server.KindStr, Max: 253},
		{Name: "token", Kind: server.KindStr, Max: 128},
		{Name: "clear_token", Kind: server.KindBool},
		{Name: "update_interval_min", Kind: server.KindInt, Min: dd.MinInterval, Max: dd.MaxInterval},
		{Name: "custom_ip", Kind: server.KindStr, Max: 15},
		{Name: "custom_ipv6", Kind: server.KindStr, Max: 45},
		{Name: "ipv6_mode", Kind: server.KindEnum, Enum: []string{"auto", "custom", "none"}},
	}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 2048, Body: body, Handler: a.serveSave},
		{ID: RouteUpdate, Method: http.MethodPost, Pattern: base + "/update", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Handler: a.serveUpdate},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// view is the settings as the page sees them: no token.
type view struct {
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`
	Domain     string `json:"domain"`
	TokenSet   bool   `json:"token_set"`
	Interval   int64  `json:"update_interval_min"`
	CustomIP   string `json:"custom_ip"`
	CustomIPv6 string `json:"custom_ipv6"`
	IPv6Mode   string `json:"ipv6_mode"`
	Ready      bool   `json:"ready"`
	FQDN       string `json:"fqdn,omitempty"`
}

func viewOf(s dd.Settings) view {
	v := view{Enabled: s.Enabled, Provider: s.Provider, Domain: s.Domain, TokenSet: s.Token != "", Interval: s.IntervalMin,
		CustomIP: s.CustomIP, CustomIPv6: s.CustomIPv6, IPv6Mode: s.IPv6Mode, Ready: s.Ready()}
	if v.Ready {
		v.FQDN = s.FQDN()
	}
	return v
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the dynamic DNS settings cannot be read or written"}}
}

func (a *Area) answer() server.Answer {
	s, err := a.d.Load()
	if err != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string]any{"settings": viewOf(s), "status": a.d.Updater.Status()}}
}

func (a *Area) serveGet(*server.Request) server.Answer { return a.answer() }

func invalid(field string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the value is not valid for this provider",
		Issues: []server.Issue{{Field: field, Code: server.CodeInvalid}}}}
}

// merged is the saved settings with the request's members over them, each checked whole.
func merged(cur dd.Settings, b server.Values) (dd.Settings, string) {
	m := map[string]string{}
	for _, k := range []string{"provider", "domain", "custom_ip", "custom_ipv6", "ipv6_mode"} {
		if b.Has(k) {
			m[k] = b.Str(k)
		}
	}
	if b.Has("token") && b.Str("token") != "" {
		m["token"] = b.Str("token")
	}
	s := dd.Apply(cur, m)
	for k, v := range m {
		if s.Values()[k] != v {
			return s, k // Apply left it out: not a valid value
		}
	}
	if b.Has("enabled") {
		s.Enabled = b.Bool("enabled")
	}
	if b.Has("update_interval_min") {
		s.IntervalMin = b.Int("update_interval_min")
	}
	if b.Bool("clear_token") {
		s.Token = ""
	}
	switch {
	case s.Domain != "" && !dd.ValidDomain(s.Provider, s.Domain):
		return s, "domain"
	case s.Token != "" && !dd.ValidToken(s.Provider, s.Token):
		return s, "token"
	}
	return s, ""
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	cur, err := a.d.Load()
	if err != nil {
		return unavailable()
	}
	s, bad := merged(cur, r.Body)
	if bad != "" {
		return invalid(bad)
	}
	if a.d.Save(s) != nil {
		return unavailable()
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSave, []string{RouteSave})
	}
	a.d.Updater.Wake()
	return a.answer()
}

func (a *Area) serveUpdate(r *server.Request) server.Answer {
	s, err := a.d.Load()
	if err != nil {
		return unavailable()
	}
	if !s.Enabled || !s.Ready() {
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "dynamic DNS is off or not set up"}}
	}
	a.d.Updater.Once(r.Ctx, s)
	return a.answer()
}
