//go:build !router

// Package swupdate is the software update of the general build's web API (package P-02): an
// owner-only status read, "check" (fetches and verifies the signed manifest) and "install"
// (fetches and verifies the binary and stages it for the root helper; asks the password again).
// Nothing is fetched except on these two owner actions.
package swupdate

import (
	"context"
	"errors"
	"net/http"
	"time"

	"nmb/internal/update"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteStatus = "update.status"
	RouteCheck  = "update.check"
	RouteApply  = "update.apply"
	base        = "/api/update"
	memberPW    = "current_password"
	maxPassword = 128
	auditCheck  = "web_update_checked"
	auditApply  = "web_update_staged"
)

// Deps are the area's outside parts (fulld: the daemon's Stager).
type Deps struct {
	Status func() update.Status
	Check  func(context.Context) (update.Offered, error)
	Stage  func(context.Context) (update.Offered, error)
	Audit  func(event string, names []string) // nil: none
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the update area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.Check == nil || d.Stage == nil {
		return nil, errors.New("update area: missing dependency")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		{ID: RouteCheck, Method: http.MethodPost, Pattern: base + "/check", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64,
			Handler: a.serveCheck},
		{ID: RouteApply, Method: http.MethodPost, Pattern: base + "/apply", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 1024,
			Body: []server.Field{{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveApply},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// Body is every route's answer: the status, and for check and apply what the release offers.
type Body struct {
	State     string `json:"state"`
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Installed string `json:"installed,omitempty"`
	Error     string `json:"error,omitempty"` // a code word (ErrorCode)
	TS        int64  `json:"ts,omitempty"`
}

func (a *Area) serveStatus(*server.Request) server.Answer {
	st := a.d.Status()
	return server.Answer{Status: http.StatusOK, Body: Body{State: st.State, Version: st.Version, Commit: st.Commit,
		Installed: st.Installed, Error: codeOfText(st.Error), TS: st.TS}}
}

func (a *Area) serveCheck(r *server.Request) server.Answer {
	a.audit(auditCheck)
	o, err := a.d.Check(r.Ctx)
	return answer(o, err, update.StateAvailable)
}

func (a *Area) serveApply(r *server.Request) server.Answer {
	if refusal := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); refusal != nil {
		return server.Answer{Err: refusal}
	}
	a.audit(auditApply)
	o, err := a.d.Stage(r.Ctx)
	return answer(o, err, update.StateStaged)
}

func answer(o update.Offered, err error, ok string) server.Answer {
	b := Body{State: ok, Available: o.Available, Version: o.Version, Commit: o.Commit, Installed: o.Installed}
	switch {
	case err != nil:
		b.State, b.Error = update.StateFailed, ErrorCode(err)
	case !o.Available:
		b.State = update.StateUpToDate
	}
	return server.Answer{Status: http.StatusOK, Body: b}
}

// ErrorCode is the word for an update error (the page's text key update.error.<code>).
func ErrorCode(err error) string {
	for _, c := range codes {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return "fetch_failed"
}

var codes = []struct {
	err  error
	code string
}{
	{update.ErrNoKey, "no_release_key"}, {update.ErrSignature, "bad_signature"}, {update.ErrManifest, "bad_manifest"},
	{update.ErrNoArch, "no_arch"}, {update.ErrNotNewer, "not_newer"}, {update.ErrUnknown, "unknown_installed"},
	{update.ErrFileSize, "bad_file"}, {update.ErrFileSHA, "bad_file"}, {update.ErrFileTooLong, "bad_file"},
	{update.ErrRedirect, "bad_redirect"},
}

// codeOfText maps a status file's error text back to its word.
func codeOfText(s string) string {
	if s == "" {
		return ""
	}
	for _, c := range codes {
		if c.err.Error() == s {
			return c.code
		}
	}
	switch s {
	case "the new nmbd did not report healthy: previous version restored":
		return "rolled_back"
	}
	return "failed"
}

func (a *Area) audit(event string) {
	if a.d.Audit != nil {
		a.d.Audit(event, nil)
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
