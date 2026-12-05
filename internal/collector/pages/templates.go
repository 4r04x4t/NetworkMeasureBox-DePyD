//go:build !router

package pages

import (
	"html/template"
	"net/http"
	"strconv"
)

// The pages' markup. html/template escapes every value by its place (text, attribute, URL);
// no value is ever marked safe.
const layout = `{{define "head"}}<!DOCTYPE html><html lang="{{.Lang}}"><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}}</title>` +
	`<link rel="stylesheet" href="/assets/collector.css"></head><body><main>` +
	`<nav aria-label="{{call .T "language"}}">{{range .Langs}}{{if .On}}<b>{{.Name}}</b> {{else}}` +
	`<a href="{{.Href}}" hreflang="{{.Code}}">{{.Name}}</a> {{end}}{{end}}</nav>{{end}}` +
	`{{define "foot"}}</main></body></html>{{end}}` +
	`{{define "msg"}}{{template "head" .}}<h1>{{call .T "title"}}</h1><p>{{.Msg}}</p>{{template "foot"}}{{end}}` +
	listPage + boxPage + diagPage + cmdPage + logsPage

const listPage = `{{define "list"}}{{template "head" .}}<h1>{{call .T "title"}}</h1>` +
	`<form method="get" action="/"><input type="hidden" name="lang" value="{{.Lang}}">` +
	`<input name="q" value="{{.Data.Q}}" maxlength="200" placeholder="{{call .T "placeholder"}}" aria-label="{{call .T "search"}}">` +
	`<button>{{call .T "search"}}</button></form>` +
	`{{if .Data.Rows}}<div class="wrap"><table><tr><th>{{call .T "box"}}</th><th>{{call .T "name"}}</th>` +
	`<th>{{call .T "case"}}</th><th>{{call .T "isp"}}</th><th>{{call .T "customer"}}</th><th>{{call .T "tests"}}</th>` +
	`<th>{{call .T "last_seen"}}</th><th>{{call .T "version"}}</th></tr>{{$l := .Lang}}{{range .Data.Rows}}` +
	`<tr><td><a href="/box/{{.UID}}?lang={{$l}}"><code>{{.UID}}</code></a></td><td>{{.Name}}</td><td>{{.Case}}</td>` +
	`<td>{{.ISP}}</td><td>{{.Account}}</td><td>{{.Speedtests}}</td><td>{{at .LastSeen}}</td><td>{{.Version}}</td></tr>` +
	`{{end}}</table></div>{{else}}<p class="muted">{{call .T "none"}}</p>{{end}}{{template "foot"}}{{end}}`

const boxPage = `{{define "box"}}{{template "head" .}}{{$l := .Lang}}{{$d := .Data}}` +
	`<p><a href="/?lang={{$l}}">← {{call .T "back"}}</a></p><h1>{{call .T "box"}} <code>{{$d.Box.UID}}</code> {{$d.Box.Name}}</h1>` +
	`<p class="muted">{{call .T "isp"}}: {{$d.Box.ISP}} · {{call .T "customer"}}: {{$d.Box.Account}} · {{call .T "case"}}: ` +
	`{{$d.Box.Case}} · {{call .T "last_seen"}}: {{at $d.Box.LastSeen}} · {{call .T "version"}}: {{$d.Box.Version}}</p>` +
	figPart + filterPart + chartPart +
	`<h2>{{call .T "recent"}}</h2><p><a href="{{$d.CSV}}">{{call .T "csv"}}</a></p>` +
	`{{if $d.Rows}}<p class="muted">{{rep (call .T "shown") "{n}" (n (len $d.Rows))}}</p><div class="wrap"><table>` +
	`<tr><th>{{call .T "time"}}</th><th>{{call .T "engine"}}</th><th>{{call .T "status"}}</th><th>{{call .T "down"}}</th>` +
	`<th>{{call .T "up"}}</th><th>Ping</th><th>{{call .T "server"}}</th></tr>{{range $d.Rows}}<tr><td>{{when .TS}}</td>` +
	`<td>{{text .Engine}}</td><td>{{text .Status}}</td><td>{{mbps .Down}}</td><td>{{mbps .Up}}</td><td>{{ms .Ping}}</td>` +
	`<td>{{text .Server}}</td></tr>{{end}}</table></div>{{else}}<p class="muted">{{call .T "no_rows"}}</p>{{end}}` +
	`{{template "foot"}}{{end}}`

const filterPart = `<form method="get" action="/box/{{$d.Box.UID}}"><input type="hidden" name="lang" value="{{$l}}">` +
	`<label>{{call .T "engine"}} <select name="engine"><option value="">{{call .T "all"}}</option>{{range $d.Engines}}` +
	`<option{{if eq . $d.Form.Engine}} selected{{end}}>{{.}}</option>{{end}}</select></label>` +
	`<label>{{call .T "status"}} <select name="result"><option value="">{{call .T "all"}}</option>` +
	`<option value="ok"{{if eq $d.Form.Result "ok"}} selected{{end}}>{{call .T "with_result"}}</option>` +
	`<option value="failed"{{if eq $d.Form.Result "failed"}} selected{{end}}>{{call .T "without"}}</option></select></label>` +
	`<label>{{call .T "from"}} <input type="date" name="from" value="{{$d.Form.From}}"></label>` +
	`<label>{{call .T "until"}} <input type="date" name="until" value="{{$d.Form.Until}}"></label>` +
	`<button>{{call .T "filter"}}</button></form>`

const chartPart = `{{if not $d.Chart.Empty}}<h2>{{call .T "chart"}}</h2><figure>` +
	`<svg viewBox="0 0 600 160" role="img" aria-label="{{call .T "chart"}}"><line class="axis" x1="0" y1="160" x2="600" y2="160"/>` +
	`<polyline class="down" points="{{$d.Chart.Down}}"/><polyline class="up" points="{{$d.Chart.Up}}"/></svg>` +
	`<figcaption><span class="k-down">■ {{call .T "down"}}</span> <span class="k-up">■ {{call .T "up"}}</span> · ` +
	`↑ {{$d.Chart.Top}} Mbit/s</figcaption></figure>{{end}}`

// css is the one style sheet (no inline style anywhere: style-src 'self').
const css = `body{font-family:system-ui,sans-serif;margin:0;background:#0f172a;color:#e2e8f0}` +
	`main{max-width:1100px;margin:0 auto;padding:16px}a{color:#38bdf8}h1{font-size:1.3rem}h2{font-size:1.05rem;margin-top:24px}` +
	`nav{font-size:12px;margin-bottom:8px}table{border-collapse:collapse;width:100%;font-size:13px}` +
	`th,td{border-bottom:1px solid #1e293b;padding:6px 8px;text-align:left}th{color:#94a3b8}.wrap{overflow-x:auto}` +
	`form{display:flex;gap:8px;flex-wrap:wrap;align-items:center}input,select{padding:6px;border-radius:6px;` +
	`border:1px solid #334155;background:#020617;color:#e2e8f0}input[name=q]{flex:1;min-width:220px}` +
	`button{padding:7px 14px;border-radius:6px;border:0;background:#0284c7;color:#fff}.muted{color:#94a3b8}` +
	`svg{width:100%;height:auto;background:#020617;border:1px solid #1e293b;border-radius:8px}` +
	`polyline{fill:none;stroke-width:1.5}.down{stroke:#38bdf8}.up{stroke:#f59e0b}.axis{stroke:#334155}` +
	`.k-down{color:#38bdf8}.k-up{color:#f59e0b}figure{margin:0}figcaption{font-size:12px;color:#94a3b8}`

func parseTemplates() *template.Template {
	return template.Must(template.New("pages").Funcs(funcs()).Parse(layout))
}

func serveCSS(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(css)+len(cssBox)))
	_, _ = w.Write([]byte(css + cssBox))
}
