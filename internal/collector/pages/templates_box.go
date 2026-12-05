//go:build !router

package pages

// waitPart lists the rows waiting in row_conflict beside the stored row of their key, with the
// server command that settles each (brief S-13 5.3).
const waitPart = `{{if $d.Conflicts}}<p><b>{{rep (call .T "conflicts") "{n}" (i64 $d.Conflicts)}}</b></p>` +
	`<p class="muted">{{call .T "wait_hint"}}</p><div class="wrap"><table><tr><th>{{call .T "time"}}</th><th></th>` +
	`<th>{{call .T "arrived"}}</th><th>{{call .T "stored_up"}}</th><th>{{call .T "on_server"}}</th></tr>{{range $d.Waiting}}` +
	`<tr><td>{{when .Received}}</td><td>{{.Kind}} {{i64 .SrcID}}{{if not .Target.Null}} {{.Target.Text}}{{end}}</td>` +
	`<td>{{text .Upload}}</td><td>{{text .Stored}}</td><td><code>{{if eq .Kind "ping_hour"}}` +
	`{{if not .Stored.Null}}upload-remove {{$d.Box.UID}} --upload {{.Stored.Text}} --dry-run{{end}}` +
	`{{else}}row-swap {{$d.Box.UID}} {{.Kind}} {{i64 .SrcID}} --yes{{end}}</code></td></tr>{{end}}</table></div>{{end}}`

// The figure cards, the diagnostics page and the command page (package GAPS-LAST); Python's
// render_box, render_diagnostics and command forms. A figure not measured shows "--".
const figPart = waitPart + `<h2>{{rep (call .T "days") "{days}" (n $d.Days)}}</h2><div class="grid">` +
	`<div class="card"><span class="muted">{{call .T "tests"}}</span><b>{{i64 $d.Fig.OK}}</b></div>` +
	`<div class="card"><span class="muted">{{call .T "without"}}</span><b>{{i64 $d.Fig.Failed}}</b></div>` +
	`<div class="card"><span class="muted">{{call .T "avg_down"}}</span><b>{{mbps $d.Fig.AvgDown}}</b></div>` +
	`<div class="card"><span class="muted">{{call .T "avg_up"}}</span><b>{{mbps $d.Fig.AvgUp}}</b></div>` +
	`<div class="card"><span class="muted">{{call .T "avg_ping"}}</span><b>{{ms $d.Fig.Ping}}</b></div>` +
	`<div class="card"><span class="muted">{{call .T "contract"}}</span><b>{{raw $d.Fig.ContractDown}} / {{raw $d.Fig.Up}} Mbit/s</b></div>` +
	`{{if $d.Fig.BelowKnown}}<div class="card"><span class="muted">{{call .T "below"}}</span>` +
	`<b>{{i64 $d.Fig.Below}} / {{i64 $d.Fig.MeasuredDown}}</b></div>{{end}}</div>` +
	`<h2>{{call .T "diag"}}</h2>{{if $d.Diag}}<p><a href="/box/{{$d.Box.UID}}/diagnostics?lang={{$l}}">` +
	`{{call .T "diag_from"}} {{at (index $d.Diag 0)}}</a> · {{call .T "diag_older"}}: {{n (len (slice $d.Diag 1))}}</p>` +
	`{{else if $d.Fig.DiagShared}}<p class="muted">{{call .T "diag_none"}}</p>{{else}}<p class="muted">{{call .T "diag_off"}}</p>{{end}}` +
	`<h2>{{call .T "remote"}}</h2><p><a href="/box/{{$d.Box.UID}}/command?lang={{$l}}">{{call .T "commands"}}</a></p>` +
	auditPart

const diagPage = `{{define "diag"}}{{template "head" .}}{{$l := .Lang}}{{$d := .Data}}` +
	`<p><a href="/box/{{$d.UID}}?lang={{$l}}">← {{call .T "box"}} {{$d.UID}}</a></p>` +
	`<h1>{{call .T "diag"}} · {{at $d.Pick}}</h1><p class="muted">{{range $d.Times}}{{if eq . $d.Pick}}<b>{{at .}}</b> ` +
	`{{else}}<a href="/box/{{$d.UID}}/diagnostics?ts={{i64 .}}&amp;lang={{$l}}">{{at .}}</a> {{end}}{{end}}</p>` +
	`<pre>{{$d.MD}}</pre>{{template "foot"}}{{end}}`

const cmdPage = `{{define "cmd"}}{{template "head" .}}{{$l := .Lang}}{{$d := .Data}}` +
	`<p><a href="/box/{{$d.UID}}?lang={{$l}}">← {{call .T "box"}} {{$d.UID}}</a></p><h1>{{call .T "remote"}}</h1>` +
	`{{if .Msg}}<p><b>{{.Msg}}</b></p>{{end}}{{if $d.RemoteOn}}<p class="muted">{{call .T "remote_hint"}}</p>` +
	`{{$act := printf "/box/%s/command?lang=%s" $d.UID $l}}` +
	`<form method="post" action="{{$act}}"><input type="hidden" name="kind" value="speedtest">` +
	`<select name="engine" aria-label="{{call .T "engine"}}">{{range $d.Engines}}<option>{{.}}</option>{{end}}</select>` +
	`<input name="server_id" maxlength="7" inputmode="numeric" placeholder="{{call .T "server_id"}}" aria-label="{{call .T "server_id"}}">` +
	`<button>{{call .T "cmd_speedtest"}}</button></form>` +
	`<form method="post" action="{{$act}}"><input type="hidden" name="kind" value="diagnostics"><button>{{call .T "cmd_diagnostics"}}</button></form>` +
	`<form method="post" action="{{$act}}"><input type="hidden" name="kind" value="upload"><button>{{call .T "cmd_upload"}}</button></form>` +
	`{{else}}<p class="muted">{{call .T "remote_off"}}</p>{{end}}` +
	`{{if $d.Rows}}<h2>{{call .T "commands"}}</h2><div class="wrap"><table><tr><th>{{call .T "time"}}</th><th></th>` +
	`<th>{{call .T "state"}}</th><th>{{call .T "result"}}</th></tr>{{range $d.Rows}}<tr><td>{{at .Created}}</td>` +
	`<td>{{.Kind}} <span class="muted">{{.Args}}</span></td><td>{{.State}}</td><td>{{.Result}}</td></tr>{{end}}</table></div>{{end}}` +
	`{{template "foot"}}{{end}}`

// cssBox is the style of the cards and the report (appended to css).
const cssBox = `.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(160px,1fr));gap:8px}` +
	`.card{background:#111827;border:1px solid #1e293b;border-radius:8px;padding:10px}.card b{display:block;font-size:1.2rem;margin-top:4px}` +
	`pre{white-space:pre-wrap;word-break:break-word;background:#020617;border:1px solid #1e293b;border-radius:8px;padding:12px;font-size:12px}` +
	`form+form{margin-top:8px}`
