//go:build !router

package iperf

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"nmb/internal/iperfpub"
	"nmb/internal/web/server"
)

// The public iPerf3 servers (package MISCGAPS a; Python's /api/iperf/servers and
// /api/iperf/probe): the bundled list, filtered; a probe of the list or of one of its servers
// (never of any other address: Python's probe connected to any host and port it was given); the
// "best server" switch of the iPerf3 schedule. Owner only.
const (
	RouteServers  = "iperf.public.servers"
	RouteProbe    = "iperf.public.probe"
	RouteBest     = "iperf.public.best"
	auditBest     = "web_iperf3_best_server"
	maxSearch     = 64
	maxHost       = 253
	codeNotListed = "not_listed"
	allContinents = "all"
)

// Public is the public server list's area.
type Public struct {
	p     *iperfpub.Picker
	audit func(event string, names []string)
}

// NewPublic makes the area over a picker with its list; audit may be nil.
func NewPublic(p *iperfpub.Picker, audit func(event string, names []string)) (*Public, error) {
	if p == nil || len(p.List) == 0 {
		return nil, errors.New("iperf public area: a picker with a list is needed")
	}
	return &Public{p: p, audit: audit}, nil
}

// continents are the list's continents and "all" (the filter's enum).
func (a *Public) continents() []string {
	out := []string{allContinents}
	for _, s := range a.p.List {
		if c := strings.ToLower(s.Continent); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// Register adds the routes.
func (a *Public) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteServers, Method: http.MethodGet, Pattern: "/api/iperf/servers", Role: server.RoleOwner, Rate: server.RateRead,
			Query: []server.Field{{Name: "continent", Kind: server.KindEnum, Enum: a.continents()},
				{Name: "search", Kind: server.KindStr, Max: maxSearch}}, Handler: a.servers},
		{ID: RouteProbe, Method: http.MethodPost, Pattern: "/api/iperf/probe", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "host", Kind: server.KindStr, Max: maxHost},
				{Name: "port", Kind: server.KindInt, Min: 1, Max: 65535}}, Handler: a.probe},
		{ID: RouteBest, Method: http.MethodPost, Pattern: "/api/iperf/best", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "on", Kind: server.KindBool, Required: true}}, Handler: a.best},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// match: the server is in the continent ("" or all: any) and its text holds the search.
func match(s iperfpub.Server, continent, search string) bool {
	if continent != "" && continent != allContinents && strings.ToLower(s.Continent) != continent {
		return false
	}
	text := strings.ToLower(s.Host + " " + s.Site + " " + s.Country + " " + s.Provider)
	return strings.Contains(text, strings.ToLower(search))
}

func (a *Public) servers(r *server.Request) server.Answer {
	list := make([]iperfpub.Server, 0, len(a.p.List))
	for _, s := range a.p.List {
		if match(s, r.Query.Str("continent"), r.Query.Str("search")) {
			list = append(list, s)
		}
	}
	return server.Answer{Body: map[string]any{"servers": list, "count": len(list), "best_on": a.p.On(),
		"last": a.p.Last(), "source": map[string]string{"url": iperfpub.SourceURL, "sha256": iperfpub.SourceSHA256, "date": iperfpub.SourceDate}}}
}

func (a *Public) probe(r *server.Request) server.Answer {
	if !r.Body.Has("host") {
		return a.probeAll(r.Ctx)
	}
	host, port := strings.ToLower(strings.TrimSpace(r.Body.Str("host"))), r.Body.Int("port")
	at := slices.IndexFunc(a.p.List, func(s iperfpub.Server) bool {
		return s.Host == host && (port == 0 || int64(s.Port) == port)
	})
	if at < 0 {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "only a server of the public list is probed",
			Issues: []server.Issue{{Field: "host", Code: codeNotListed}}}}
	}
	rs := a.p.Prober.Probe(r.Ctx, a.p.List[at:at+1])
	return server.Answer{Body: map[string]any{"results": rs}}
}

func (a *Public) probeAll(ctx context.Context) server.Answer {
	rs, err := a.p.ProbeAll(ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no server list"}}
	}
	body := map[string]any{"results": rs}
	if b, ok := iperfpub.Best(rs); ok {
		body["best"] = b
	}
	return server.Answer{Body: body}
}

func (a *Public) best(r *server.Request) server.Answer {
	on := r.Body.Bool("on")
	if err := a.p.Set(on); err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the option could not be saved"}}
	}
	if a.audit != nil {
		state := "off"
		if on {
			state = "on"
		}
		a.audit(auditBest, []string{RouteBest, state})
	}
	return server.Answer{Body: map[string]bool{"best_on": on}}
}
