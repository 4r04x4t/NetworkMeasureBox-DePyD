package dossier

import (
	"strings"
	"time"

	"nmb/internal/report/figures"
)

// Summary is the dossier's short text (the mail's plain part, package GAPS-5): the facts, the
// contract, the verdict and the key figures in lang, one "label: value" a line, and the mail's
// subject line (the title, the box and the verdict). It reads nothing but d.
func Summary(c Catalogue, lang string, d *Data) (subject, text string, err error) {
	if !Known(lang) || c[lang] == nil {
		return "", "", ErrLang
	}
	if d.End-d.Start < MinWindow || d.End-d.Start > MaxWindow {
		return "", "", ErrWindow
	}
	zone := d.Zone
	if zone == nil {
		zone = time.UTC
	}
	r := renderer{c: c, lang: lang, zone: zone}
	rep := figures.Compute(inputs(d))
	var v view
	v.Title = r.t("report.title")
	r.header(&v, d, &rep)
	r.contract(&v, d)
	r.verdict(&v, &rep)
	var b strings.Builder
	b.WriteString(v.Title + "\n\n")
	writeKPIs(&b, v.Facts)
	b.WriteString("\n" + v.ContractTitle + "\n")
	if len(v.Contract) == 0 {
		b.WriteString(v.ContractNone + "\n")
	}
	writeKPIs(&b, v.Contract)
	b.WriteString("\n" + v.VerdictTitle + ": " + v.Verdict + "\n" + v.VerdictNote + "\n\n")
	writeKPIs(&b, v.KPIs)
	b.WriteString("\n" + r.t("report.footer", "box", orUnknown(r, d.BoxID), "from", r.time(d.Start), "to", r.time(d.End),
		"generated", r.time(d.Generated), "version", orUnknown(r, d.Version)) + "\n")
	return v.Title + " - " + orUnknown(r, d.BoxID) + " - " + v.Verdict, b.String(), nil
}

func writeKPIs(b *strings.Builder, ks []kpi) {
	for _, k := range ks {
		b.WriteString(k.Label + ": " + k.Value + "\n")
	}
}
