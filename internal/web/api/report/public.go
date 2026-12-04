//go:build !router

package report

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"nmb/internal/report/dossier"
	"nmb/internal/web/server"
)

// The public results (package SMALLGAPS d; Python's [web] public_results, nmb/web/results_page.py):
// /api/results (areas route under /api/ only; Python's /results itself is not routed, F-04e's
// transport group would have to change), the last 24 hours' dossier and its ping, speed and outage CSV files, read only. The
// routes are server.RolePublic: the owner's session always opens them; without a session they
// answer only while web.public_results is on and the peer is a client of the box's own LAN
// (server.Config.PublicResults and PublicPeer; never the WAN or a VPN), rate-limited per peer
// (server.RatePublic). Nothing of them names a setting or a secret: the detailed speed file and
// the event log (raw engine answers, addresses) stay the owner's.
const (
	RouteResults       = "results.page"
	RouteResultsReport = "results.report"
	RouteResultsCSV    = "results.csv"
	pathResults        = "/api/results"
	pathResultsReport  = "/api/results/report"
	pathResultsCSV     = "/api/results/csv/{kind}"
	pathResultsCSVBase = "/api/results/csv/"
	publicWindow       = 24 * time.Hour
	publicLang         = "en"
)

// publicKinds are the CSV files of the public results.
func publicKinds() []string { return []string{KindPing, KindSpeed, KindOutages} }

func (a *Area) registerPublic(r Registrar) error {
	return registerAll(r, []server.Route{
		{ID: RouteResults, Method: http.MethodGet, Pattern: pathResults, Role: server.RolePublic, Rate: server.RatePublic,
			Lang: true, Handler: a.serveResults},
		{ID: RouteResultsReport, Method: http.MethodGet, Pattern: pathResultsReport, Role: server.RolePublic, Rate: server.RatePublic,
			Lang: true, Handler: a.serveResultsReport},
		{ID: RouteResultsCSV, Method: http.MethodGet, Pattern: pathResultsCSV, Role: server.RolePublic, Rate: server.RatePublic,
			Handler: a.serveResultsCSV},
	})
}

// lang is ?lang when it is a language of the build (the UI's pt-BR is the report's pt_br),
// else English.
func lang(r *server.Request) string {
	l := strings.Replace(r.Query.Str("lang"), "pt-BR", "pt_br", 1)
	if r.Query.Has("lang") && dossier.Known(l) {
		return l
	}
	return publicLang
}

func (a *Area) serveResults(r *server.Request) server.Answer {
	l := lang(r)
	q := "?lang=" + l
	b, err := dossier.ResultsPage(a.d.Catalogue, l, dossier.ResultLinks{Report: pathResultsReport + q,
		Speed: pathResultsCSVBase + KindSpeed, Ping: pathResultsCSVBase + KindPing, Outages: pathResultsCSVBase + KindOutages})
	if err != nil {
		return refuse(server.CodeInternal, "", "the page could not be made")
	}
	return server.Answer{Body: server.Document{Type: server.DocHTML, Inline: true, Bytes: b}}
}

// lastDay is the public window: the 24 hours ending now.
func (a *Area) lastDay() (int64, int64) {
	end := a.d.Clock.Wall().UnixMilli()
	return end - publicWindow.Milliseconds(), end
}

func (a *Area) serveResultsReport(r *server.Request) server.Answer {
	start, end := a.lastDay()
	links := csvLinks(pathResultsCSVBase, "")
	links.SpeedDetailed, links.Events = "", ""
	return a.dossier(r.Ctx, lang(r), start, end, links)
}

func (a *Area) serveResultsCSV(r *server.Request) server.Answer {
	kind := r.Path["kind"]
	if !slices.Contains(publicKinds(), kind) {
		return refuse(server.CodeNotFound, "", "no such file")
	}
	start, end := a.lastDay()
	return a.csv(r.Ctx, kind, start, end)
}
