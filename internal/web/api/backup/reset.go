//go:build !router

package backup

import (
	"net/http"
	"strconv"

	"nmb/internal/web/server"
)

// The factory reset (brief GAPS 1; package RESET; Python nmb/common/backup.py factory_reset).
// Owner only, the password again and the typed word, rate limited and audited. A backup without
// secrets is stored on the box first; when it cannot be made nothing is cleared. Then nmbd's own
// settings files go (the page's settings, the bot's and the box's, the add-on choices), the
// history only when ticked, and last the root helper removes the root-owned secrets the owner
// ticked (login, bot, VPN keys) and restarts nmbd, which starts with the defaults.

// The reset's route, typed word, audit event and the parts the owner may tick.
const (
	RouteReset = "backup.reset"
	ResetWord  = "RESET"
	auditReset = "web_factory_reset"
	// Parts handed to the root helper (maint.ResetParts).
	PartLogin = "login"
	PartBot   = "bot"
	PartVPN   = "vpn"
)

// Results of one part of the reset.
const (
	resDone      = "done"
	resFailed    = "failed"
	resSkipped   = "skipped"
	resAtRestart = "at_restart"
	resRequested = "requested"
)

// Reset is what a factory reset may erase besides the override file. A nil func is not offered.
type Reset struct {
	// EraseHistory marks the history for erasing at nmbd's next start.
	EraseHistory func() error
	// PageFiles removes the other settings nmbd keeps in its state folder (dynamic DNS, the
	// bot's and the box's settings, the add-on choices).
	PageFiles func() error
	// OwnLogin removes nmbd's own login file (the root part removes root's).
	OwnLogin func() error
	// Root asks the root helper to remove the parts' root-owned files and restart nmbd.
	Root func(parts []string) error
}

// ResetResult is the reset's answer: the stored backup's slot and each part's result ("done",
// "failed", "at_restart", "skipped", "requested").
type ResetResult struct {
	Backup    int      `json:"backup"`
	Overrides string   `json:"overrides"`
	History   string   `json:"history"`
	Stored    string   `json:"stored"`
	Login     string   `json:"login"`
	Cleared   []string `json:"cleared"`
	Restart   string   `json:"restart"`
}

func (a *Area) resetRoute() server.Route {
	body := []server.Field{{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword},
		{Name: "confirm", Kind: server.KindStr, Required: true, Min: 1, Max: 16},
		{Name: "history", Kind: server.KindBool}, {Name: "stored", Kind: server.KindBool}}
	for _, p := range []string{PartLogin, PartBot, PartVPN} {
		body = append(body, server.Field{Name: p, Kind: server.KindBool})
	}
	return server.Route{ID: RouteReset, Method: http.MethodPost, Pattern: base + "/reset", Role: server.RoleOwner,
		Rate: server.RateAction, MaxBody: 1024, Body: body, Handler: a.serveReset}
}

func (a *Area) serveReset(r *server.Request) server.Answer {
	if r.Body.Str("confirm") != ResetWord {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "type the confirmation word",
			Issues: []server.Issue{{Field: "confirm", Code: server.CodeInvalid}}}}
	}
	if refusal := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); refusal != nil {
		return server.Answer{Err: refusal}
	}
	slot, err := a.SaveStored(r.Ctx, RouteReset)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the backup before the reset could not be stored; nothing was reset"}}
	}
	res := ResetResult{Backup: slot, Overrides: resFailed, History: resSkipped, Stored: resSkipped, Login: resSkipped, Cleared: []string{}, Restart: resSkipped}
	if a.d.WriteOverrides != nil && a.d.WriteOverrides("") == nil && ran(a.d.Reset.PageFiles) {
		res.Overrides = resDone
	}
	if r.Body.Bool("history") {
		res.History = resFailed
		if a.d.Reset.EraseHistory != nil && a.d.Reset.EraseHistory() == nil {
			res.History = resAtRestart
		}
	}
	if r.Body.Bool("stored") {
		res.Stored = a.removeStored(slot)
	}
	a.resetRoot(r, &res)
	a.audit(auditReset, RouteReset, "backup:"+strconv.Itoa(slot), "overrides:"+res.Overrides, "history:"+res.History,
		"stored:"+res.Stored, "login:"+res.Login, "restart:"+res.Restart)
	return server.Answer{Body: res}
}

// resetRoot clears nmbd's own login file when the login is ticked and hands the ticked parts to
// the root helper, which restarts nmbd.
func (a *Area) resetRoot(r *server.Request, res *ResetResult) {
	if r.Body.Bool(PartLogin) {
		res.Login = resFailed
		if a.d.Reset.OwnLogin != nil && a.d.Reset.OwnLogin() == nil {
			res.Login = resRequested
			res.Cleared = append(res.Cleared, PartLogin)
		}
	}
	for _, p := range []string{PartBot, PartVPN} {
		if r.Body.Bool(p) {
			res.Cleared = append(res.Cleared, p)
		}
	}
	if a.d.Reset.Root == nil {
		res.Restart = resFailed
		return
	}
	res.Restart = resRequested
	if a.d.Reset.Root(res.Cleared) != nil {
		res.Restart = resFailed
	}
}

// ran: fn is nil or ran without an error.
func ran(fn func() error) bool { return fn == nil || fn() == nil }

// removeStored removes every stored backup but keep, the one made before this reset.
func (a *Area) removeStored(keep int) string {
	if a.d.Files == nil {
		return resFailed
	}
	for i := 1; i <= MaxStored; i++ {
		if i != keep && a.d.Files.Remove(SlotName(i)) != nil {
			return resFailed
		}
	}
	return resDone
}
