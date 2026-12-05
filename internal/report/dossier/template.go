package dossier

import (
	_ "embed"
	"html/template"
	"strings"
	"sync"
)

//go:embed dossier.html.tmpl
var pageText string

//go:embed dossier.css
var cssText string

// page is the dossier's template, parsed once on first use; the style is the package's own fixed
// text, put in as template text (trusted), never a value.
var page = &lazyPage{name: "dossier", text: func() string { return withCSS(pageText) }}

// lazyPage is a page template parsed on its first use, not in package initialisation (F-06 5.8).
// The text is the package's embedded file, so a parse error is a programming error and panics,
// as template.Must did at start; the render tests parse every page.
type lazyPage struct {
	once sync.Once
	name string
	text func() string
	t    *template.Template
}

// get returns the parsed template.
func (p *lazyPage) get() *template.Template {
	p.once.Do(func() { p.t = template.Must(template.New(p.name).Parse(p.text())) })
	return p.t
}

// withCSS puts the package's style in place of the css placeholder.
func withCSS(text string) string { return strings.Replace(text, `{{template "css"}}`, cssText, 1) }
