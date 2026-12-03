package dossier

import (
	_ "embed"
	"html/template"
	"strings"
)

//go:embed dossier.html.tmpl
var pageText string

//go:embed dossier.css
var cssText string

// page is the dossier's template, parsed once; the style is the package's own fixed text, put
// in as template text (trusted), never a value.
var page = template.Must(template.New("dossier").Parse(strings.Replace(pageText, `{{template "css"}}`, cssText, 1)))
