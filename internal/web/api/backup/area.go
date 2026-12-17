//go:build !router

// Package backup is the settings backup and restore of the general build's web API: an
// owner-only download of root's nmb.conf, the web page's override file and the services' owner
// settings (the blocker's state, lists and own names; the WireGuard server's settings and its
// devices' public keys), and a restore of the same file with a checked format, a dry-run diff
// and a password re-check.
//
// Secrets: root's file leaves with its secret values cut unless the owner ticks "include
// secrets", which re-asks the password. No private key is ever in the file: the WireGuard
// server's key stays in nmb-wg's folder and the bot's token in nmb-bot's, neither of which nmbd
// can read; the bot's chat languages are in that folder too and are not in the file.
//
// A restore writes only what nmbd may write: the override file and the services' settings
// through their own sockets. Root's file is shown in the diff and never written. It never stops
// the WireGuard server nor removes a device, so the owner is never cut off by a restore.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteExport  = "backup.export"
	RouteCheck   = "backup.check"
	RouteRestore = "backup.restore"
	base         = "/api/backup"
	memberPW     = "current_password"
	memberFile   = "archive"
	maxPassword  = 128
	auditExport  = "web_backup_exported"
	auditRestore = "web_backup_restored"
)

// Deps are the area's outside parts. A nil reader leaves its part out of the file; a reader
// that fails leaves it out too (null), and a restore leaves that part alone.
type Deps struct {
	Clock clock.Clock
	// Config is root's nmb.conf as text.
	Config func() (string, error)
	// Overrides is the override file ("" when there is none); Check refuses a file the daemon
	// would not take whole; Write replaces it ("" removes it).
	Overrides      func() (string, error)
	CheckOverrides func(string) error
	WriteOverrides func(string) error
	Adblock        func(context.Context) (AdblockPart, error)
	WG             func(context.Context) (WGPart, error)
	// Do runs one service call; ok false with the service's code.
	AdblockDo func(context.Context, Op) (bool, string, error)
	WGDo      func(context.Context, Op) (bool, string, error)
	Audit     func(event string, names []string) // nil: none
	// Files is the state folder's stored backups (brief GAPS 1); nil: the stored routes answer
	// unavailable.
	Files Files
	// Reset is what a factory reset may erase besides the override file.
	Reset Reset
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the backup area.
type Area struct {
	d    Deps
	keys *schema.Table
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Clock == nil {
		return nil, errors.New("backup area: clock is needed")
	}
	return &Area{d: d, keys: schema.Load()}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	pw := server.Field{Name: memberPW, Kind: server.KindStr, Max: maxPassword}
	file := server.Field{Name: memberFile, Kind: server.KindStr, Required: true, Min: 2, Max: MaxArchive}
	body := int64(MaxArchive + 4096)
	for _, rt := range []server.Route{
		{ID: RouteExport, Method: http.MethodPost, Pattern: base + "/export", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 1024,
			Body: []server.Field{{Name: "secrets", Kind: server.KindBool}, pw}, Handler: a.serveExport},
		{ID: RouteCheck, Method: http.MethodPost, Pattern: base + "/check", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: body,
			Body: []server.Field{file}, Handler: a.serveCheck},
		{ID: RouteRestore, Method: http.MethodPost, Pattern: base + "/restore", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: body,
			Body: []server.Field{file, {Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveRestore},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	for _, rt := range a.storedRoutes() {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// snapshot reads every part the box has now; secrets: root's file whole.
func (a *Area) snapshot(ctx context.Context, secrets bool) Archive {
	ar := Archive{Format: Format, Version: Version, Made: a.d.Clock.Wall().Unix(), Secrets: secrets}
	if a.d.Config != nil {
		if s, err := a.d.Config(); err == nil && len(s) <= maxConfig && text(s) {
			if !secrets {
				s, ar.Redacted = Redact(s, a.keys)
			}
			ar.Config = &s
		}
	}
	if a.d.Overrides != nil {
		if s, err := a.d.Overrides(); err == nil {
			ar.Overrides = &s
		}
	}
	if a.d.Adblock != nil {
		if p, err := a.d.Adblock(ctx); err == nil && p.valid() {
			ar.Adblock = &p
		}
	}
	if a.d.WG != nil {
		if p, err := a.d.WG(ctx); err == nil && p.valid() {
			ar.WG = &p
		}
	}
	return ar
}

// ExportJSON returns an indented JSON snapshot with secrets redacted.
func (a *Area) ExportJSON(ctx context.Context) ([]byte, error) {
	return json.MarshalIndent(a.snapshot(ctx, false), "", "  ")
}

func (a *Area) serveExport(r *server.Request) server.Answer {
	secrets := r.Body.Bool("secrets")
	if secrets {
		pw := []byte(r.Body.Str(memberPW))
		if refusal := loginRefusal(r.Confirm(pw)); refusal != nil {
			return server.Answer{Err: refusal}
		}
	}
	ar := a.snapshot(r.Ctx, secrets)
	a.audit(auditExport, RouteExport, map[bool]string{true: "secrets", false: "plain"}[secrets])
	return server.Answer{Body: ar}
}

// checked is an archive read from the body, or the refusal.
func (a *Area) checked(r *server.Request) (Archive, *server.Error) {
	ar, err := Parse([]byte(r.Body.Str(memberFile)))
	if err != nil {
		return Archive{}, &server.Error{Code: server.CodeInvalid, Detail: "not a settings backup of this box's form",
			Issues: []server.Issue{{Field: memberFile, Code: server.CodeInvalid}}}
	}
	if ar.Overrides != nil && a.d.CheckOverrides != nil && a.d.CheckOverrides(*ar.Overrides) != nil {
		return Archive{}, &server.Error{Code: server.CodeInvalid, Detail: "the archive's web settings are refused",
			Issues: []server.Issue{{Field: memberFile, Code: server.CodeInvalid}}}
	}
	return ar, nil
}

// Diff is the answer of a check and of a restore.
type Diff struct {
	Made    int64    `json:"made_ts"`
	Secrets bool     `json:"secrets"`
	Parts   []string `json:"parts"`   // the parts the archive has and the box can read
	Missing []string `json:"missing"` // in the archive, not readable on the box now
	Changes []Change `json:"changes"`
}

func (a *Area) diff(ctx context.Context, ar Archive) (Diff, []step) {
	cur := a.snapshot(ctx, true)
	steps := plan(cur, ar, a.keys)
	d := Diff{Made: ar.Made, Secrets: ar.Secrets, Parts: []string{}, Missing: []string{}, Changes: make([]Change, 0, len(steps))}
	for _, p := range []struct {
		name      string
		have, got bool
	}{{partConfig, ar.Config != nil, cur.Config != nil}, {partOverrides, ar.Overrides != nil, cur.Overrides != nil},
		{partAdblock, ar.Adblock != nil, cur.Adblock != nil}, {partWG, ar.WG != nil, cur.WG != nil}} {
		switch {
		case p.have && p.got:
			d.Parts = append(d.Parts, p.name)
		case p.have:
			d.Missing = append(d.Missing, p.name)
		}
	}
	for _, s := range steps {
		d.Changes = append(d.Changes, s.Change)
	}
	return d, steps
}

func (a *Area) serveCheck(r *server.Request) server.Answer {
	ar, refusal := a.checked(r)
	if refusal != nil {
		return server.Answer{Err: refusal}
	}
	d, _ := a.diff(r.Ctx, ar)
	return server.Answer{Body: d}
}

func (a *Area) serveRestore(r *server.Request) server.Answer {
	ar, refusal := a.checked(r)
	if refusal != nil {
		return server.Answer{Err: refusal}
	}
	pw := []byte(r.Body.Str(memberPW))
	if refusal := loginRefusal(r.Confirm(pw)); refusal != nil {
		return server.Answer{Err: refusal}
	}
	d, steps := a.diff(r.Ctx, ar)
	done, results := map[string]bool{}, map[string]string{}
	for i, s := range steps {
		if !s.Apply {
			continue
		}
		res, once := results[partOverrides], s.Part == partOverrides
		if !once || res == "" {
			res = a.apply(r.Ctx, s, ar)
		}
		if once {
			results[partOverrides] = res // the file is written whole, once
		}
		d.Changes[i].Result, done[s.Part] = res, done[s.Part] || res == "done"
	}
	names := []string{RouteRestore}
	for _, p := range d.Parts {
		if done[p] {
			names = append(names, p)
		}
	}
	a.audit(auditRestore, names...)
	return server.Answer{Body: d}
}

// apply makes one change: the override file whole, or one service call.
func (a *Area) apply(ctx context.Context, s step, ar Archive) string {
	var ok bool
	var code string
	var err error
	switch {
	case s.Part == partOverrides && a.d.WriteOverrides != nil:
		err, ok = a.d.WriteOverrides(*ar.Overrides), true
	case s.Part == partAdblock && a.d.AdblockDo != nil:
		ok, code, err = a.d.AdblockDo(ctx, *s.op)
	case s.Part == partWG && a.d.WGDo != nil:
		ok, code, err = a.d.WGDo(ctx, *s.op)
	default:
		return "failed"
	}
	switch {
	case err != nil:
		return "failed"
	case !ok && code != "":
		return code
	case !ok:
		return "failed"
	}
	return "done"
}

func (a *Area) audit(event string, names ...string) {
	if a.d.Audit != nil {
		a.d.Audit(event, names)
	}
}

func loginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	case lite.LoginNoLogin:
		return &server.Error{Code: server.CodeNotConfigured, Detail: "no login is set on this box"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}

func seconds(d time.Duration) int64 { return max(int64((d+time.Second-1)/time.Second), 1) }
