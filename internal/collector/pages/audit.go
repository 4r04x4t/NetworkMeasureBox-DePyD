//go:build !router

package pages

import (
	"net/http"
	"net/url"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/store"
)

// The box page's audit section and the log lines page (brief S-13 7.1, 7.2): every chain of
// the box with its source, an audit conflict with the times and addresses of both uploads, and
// the stored log lines newest first with level and component filters. Every value is escaped by
// html/template; a line is shown as text, never as markup.

const (
	logsSuffix  = "/logs"
	maxLogShown = 500
	maxFilter   = 32
)

type auditData struct {
	Chains     []store.AuditChain
	Conflicts  []store.AuditConflict
	InConflict bool
}

func (h *Handler) auditOf(uid string) (auditData, error) {
	chains, err := h.o.Store.AuditChains(uid)
	if err != nil {
		return auditData{}, err
	}
	confl, err := h.o.Store.AuditConflicts(uid)
	d := auditData{Chains: chains, Conflicts: confl}
	for _, c := range chains {
		d.InConflict = d.InConflict || c.Rotated == 0 && c.ConflictAt > 0
	}
	return d, err
}

const auditPart = `<h2>{{call .T "audit"}}</h2>{{$a := $d.Audit}}{{if $a.InConflict}}<p><b>{{call .T "audit_conflict"}}</b></p>` +
	`<p class="muted">{{call .T "conflict_hint"}}</p><p><code>audit-rotate {{$d.Box.UID}} --yes</code></p>{{end}}` +
	`{{if $a.Chains}}<p class="muted">{{call .T "chain_hint"}}</p><div class="wrap"><table><tr><th>{{call .T "chain"}}</th>` +
	`<th>{{call .T "opened"}}</th><th>{{call .T "source"}}</th><th>{{call .T "records"}}</th><th>{{call .T "state"}}</th></tr>` +
	`{{range $a.Chains}}<tr><td><code>{{.Chain}}</code></td><td>{{at .Opened}}</td><td>{{.Source}}</td>` +
	`<td>{{i64 .FirstSeq}}–{{i64 .LastSeq}}</td><td>{{if .Rotated}}{{call $.T "rotated"}}{{else if .Closed}}{{call $.T "closed"}}` +
	`{{else}}{{call $.T "current"}}{{end}}{{if .ConflictAt}} · <b>{{call $.T "audit_conflict"}}</b> {{at .ConflictAt}}{{end}}` +
	`{{if .Refused}} · {{rep (call $.T "refused_n") "{n}" (i64 .Refused)}}{{end}}</td></tr>{{end}}</table></div>` +
	`{{else}}<p class="muted">{{call .T "audit_none"}}</p>{{end}}` +
	`{{if $a.Conflicts}}<div class="wrap"><table><tr><th>{{call .T "chain"}}</th><th>{{call .T "records"}}</th>` +
	`<th>{{call .T "other_version"}}</th><th>{{call .T "stored_version"}}</th></tr>{{range $a.Conflicts}}` +
	`<tr><td><code>{{.Chain}}</code></td><td>{{i64 .Seq}}</td><td>{{at .Received}} · {{.Source}}</td>` +
	`<td>{{when .StoredReceived}} · {{text .StoredSource}}</td></tr>{{end}}</table></div>{{end}}` +
	`<p><a href="/box/{{$d.Box.UID}}/logs?lang={{$l}}">{{call .T "logs"}}</a></p>`

const logsPage = `{{define "logs"}}{{template "head" .}}{{$l := .Lang}}{{$d := .Data}}` +
	`<p><a href="/box/{{$d.UID}}?lang={{$l}}">← {{call .T "box"}} {{$d.UID}}</a></p><h1>{{call .T "logs"}}</h1>` +
	`<form method="get" action="/box/{{$d.UID}}/logs"><input type="hidden" name="lang" value="{{$l}}">` +
	`<label>{{call .T "level"}} <input name="level" maxlength="32" value="{{$d.Filter.Level}}"></label>` +
	`<label>{{call .T "component"}} <input name="comp" maxlength="32" value="{{$d.Filter.Comp}}"></label>` +
	`<button>{{call .T "filter"}}</button></form>{{if $d.Lines}}<div class="wrap"><table><tr><th>{{call .T "time"}}</th>` +
	`<th>{{call .T "level"}}</th><th>{{call .T "component"}}</th><th></th></tr>{{range $d.Lines}}<tr><td>{{.Day}}</td>` +
	`<td>{{.Level}}</td><td>{{.Comp}}</td><td><code>{{.Text}}</code></td></tr>{{end}}</table></div>` +
	`{{else}}<p class="muted">{{call .T "logs_none"}}</p>{{end}}{{template "foot"}}{{end}}`

type logsData struct {
	UID    string
	Filter logstore.Filter
	Lines  []logstore.Line
}

func (h *Handler) logsPage(w http.ResponseWriter, r *http.Request, l lang, uid string) {
	if _, found, err := h.o.Store.Box(uid); err != nil || !found || h.o.Logs == nil {
		h.notFound(w, l)
		return
	}
	f := filterOf(r.URL.Query())
	lines, err := h.o.Logs.Read(uid, f, maxLogShown)
	if err != nil {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	p := newPage(l, boxPrefix+uid+logsSuffix+"?"+url.Values{"level": {f.Level}, "comp": {f.Comp}}.Encode(), kLogs)
	p.Data = logsData{UID: uid, Filter: f, Lines: lines}
	h.render(w, http.StatusOK, "logs", p)
}

// filterOf takes level and comp only when each is a short code (a-z, 0-9, _): anything else is
// no filter.
func filterOf(q url.Values) logstore.Filter {
	return logstore.Filter{Level: codeOrNone(q.Get("level")), Comp: codeOrNone(q.Get("comp"))}
}

func codeOrNone(s string) string {
	if len(s) > maxFilter {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return s
}
