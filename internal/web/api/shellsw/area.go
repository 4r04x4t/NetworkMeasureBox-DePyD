//go:build !router

// Package shellsw is the owner's remote shell switch of the general build's web API (brief
// P-16): the state the root helper publishes, a change (on/off, keys only) after the owner's
// password is checked again, and the confirmation of a change that removed a way in. nmbd holds
// no right: it writes one small request file and the root helper decides.
package shellsw

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"nmb/internal/remote"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet     = "system.remote.get"
	RouteSet     = "system.remote.set"
	RouteConfirm = "system.remote.confirm"
	base         = "/api/system/remote-shell"
	auditSet     = "web_remote_shell_changed"
	auditConfirm = "web_remote_shell_confirmed"
	memberPW     = "current_password"
	maxBody      = 512
	// staleAfter: a status older than this means the helper is not running (the timer runs every 30 s).
	staleAfter = 120
)

// Deps are the area's outside parts.
type Deps struct {
	Status func() (remote.Status, error)
	Write  func(b []byte) error // the request file (atomic)
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the switch.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.Write == nil || d.Random == nil || d.Now == nil {
		return nil, errors.New("remote shell area: status, write, random and clock are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSet, Method: http.MethodPost, Pattern: base, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "enabled", Kind: server.KindBool, Required: true}, {Name: "keys_only", Kind: server.KindBool, Required: true},
				{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}}, Handler: a.serveSet},
		{ID: RouteConfirm, Method: http.MethodPost, Pattern: base + "/confirm", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "id", Kind: server.KindStr, Required: true, Min: 16, Max: 16, Check: remote.IDOK}}, Handler: a.serveConfirm},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// View is the page's record.
type View struct {
	remote.Status
	Helper  string `json:"helper"`   // ok, stale, missing
	OverSSH bool   `json:"over_ssh"` // this request came from the loopback (a port forward)
	Now     int64  `json:"now"`
}

func (a *Area) view(r *server.Request) View {
	st, err := a.d.Status()
	v := View{Status: st, Helper: "ok", OverSSH: r.Peer.IsLoopback(), Now: a.d.Now().Unix()}
	switch {
	case err != nil:
		v = View{Helper: "missing", OverSSH: v.OverSSH, Now: v.Now}
	case v.Now-st.Checked > staleAfter:
		v.Helper = "stale"
	}
	return v
}

func (a *Area) serveGet(r *server.Request) server.Answer { return server.Answer{Body: a.view(r)} }

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func (a *Area) serveSet(r *server.Request) server.Answer {
	enabled, keysOnly := r.Body.Bool("enabled"), r.Body.Bool("keys_only")
	v := a.view(r)
	if v.Helper == "missing" {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	// Never locked out (brief 4.3): no "off" over the server itself, no keys only without a key.
	if !enabled && v.OverSSH {
		return issue("enabled", "over_ssh")
	}
	if keysOnly && v.Accounts == 0 {
		return issue("keys_only", "no_key")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	id, err := a.newID()
	if err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	b, _ := json.Marshal(remote.Want{Enabled: enabled, KeysOnly: keysOnly, ID: id, ConfirmS: remote.ConfirmDefault})
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSet, []string{onOff(enabled), "keys_only_" + onOff(keysOnly)})
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": id, "confirm_s": remote.ConfirmDefault}}
}

func (a *Area) serveConfirm(r *server.Request) server.Answer {
	id := r.Body.Str("id")
	v := a.view(r)
	if v.PendingID != id {
		return issue("id", "no_pending")
	}
	b, _ := json.Marshal(remote.Want{ID: id, Confirm: true})
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	if a.d.Audit != nil {
		a.d.Audit(auditConfirm, nil)
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": id}}
}

// issue is a refusal of the lockout rules, its reason as the issue's code.
func issue(field, code string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeNotAllowed, Detail: code, Issues: []server.Issue{{Field: field, Code: code}}}}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (a *Area) newID() (string, error) {
	var p [8]byte
	if err := a.d.Random(p[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(p[:]), nil
}

func loginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins"}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked"}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}
