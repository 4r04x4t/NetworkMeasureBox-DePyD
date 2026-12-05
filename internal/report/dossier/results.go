package dossier

import (
	"bytes"
	_ "embed"

	"nmb/internal/donate"
)

// The public results page (package SMALLGAPS d; Python's /results): the links to the last 24
// hours' report and CSV files, in the box's language. It names no setting and no secret. At its
// foot the project's donation addresses (package SUPPORT); the page may run no script (its CSP),
// so a click on an address selects the whole of it for copying.

//go:embed results.html.tmpl
var resultsText string

var resultsPage = &lazyPage{name: "results", text: func() string { return resultsText }}

// ResultLinks are the page's addresses.
type ResultLinks struct{ Report, Speed, Ping, Outages string }

type resultsLink struct{ Href, Text string }

type resultsView struct {
	Lang, Title, Intro, Note string
	Links                    []resultsLink
	DonateTitle, DonateText  string
	Donate                   []donate.Address
}

// ResultsPage renders the page in lang.
func ResultsPage(c Catalogue, lang string, l ResultLinks) ([]byte, error) {
	if !Known(lang) || c[lang] == nil {
		return nil, ErrLang
	}
	r := renderer{c: c, lang: lang}
	v := resultsView{Lang: htmlLang(lang), Title: r.t("results.title"), Intro: r.t("results.intro"), Note: r.t("results.note"),
		Links: []resultsLink{{l.Report, r.t("results.report")}, {l.Speed, r.t("results.speed")},
			{l.Ping, r.t("results.ping")}, {l.Outages, r.t("results.outages")}},
		DonateTitle: r.t("results.donate_title"), DonateText: r.t("results.donate_text"), Donate: donate.Addresses()}
	var b bytes.Buffer
	if err := resultsPage.get().Execute(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
