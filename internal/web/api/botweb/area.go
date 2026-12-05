//go:build !router

// Package botweb is the Telegram bot's page of the general build's web API (package BOT-WEB):
// the bot's status, saving its token and settings, pairing a chat, a test message and a start or
// stop. Every route is the owner's (a session and CSRF); saving asks for the password again;
// pairing and the test message are rate-limited. nmbd holds no right: it writes one small
// request file (and, for a new token, a 0600 token file the root helper deletes at once) and
// reads what the helper publishes. The token is never shown back: only whether one is set.
package botweb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/botact"
	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
)

// Route ids and fixed words.
const (
	RouteState   = "telegram.get"
	RouteRefresh = "telegram.refresh"
	RouteSave    = "telegram.save"
	RoutePair    = "telegram.pair"
	RouteTest    = "telegram.test"
	RouteService = "telegram.service"
	RouteConfirm = "telegram.confirm"
	RouteRemove  = "telegram.remove"
	memberPW     = "current_password"
	maxBody      = 1024
	tokenMax     = 128
	nameMax      = 96 // bytes; secret.ValidName counts 24 characters
	// Cooldown is the least time between two pairings, and between two test messages.
	Cooldown = 30 * time.Second
	// EventSource is the events row's source; each action's kind is EventPrefix + the action.
	EventSource = "web"
	EventPrefix = "telegram_bot_"
	auditPrefix = "web_telegram_"
)

// Deps are the area's outside parts.
type Deps struct {
	Status  func() (botact.Status, error) // the helper's published status
	Result  func() (botact.Result, error) // the helper's last result
	Helper  func() bool                   // the helper is installed (its folder exists)
	Write   func(b []byte) error          // the request file (atomic)
	Stage   func(token []byte) error      // the token file (0600, atomic)
	Unstage func()                        // removes the token file
	// Conf keeps nmbd's own bot settings (telegram.language, .name, .notify_speed) in step with
	// a save, so that the settings page and the bot agree.
	Conf   func(language, name, notify string) error
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
	Event  func(kind string) // one events row
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the Telegram bot's page.
type Area struct {
	d    Deps
	mu   sync.Mutex
	last map[string]time.Time // pair, test: when last asked
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.Result == nil || d.Helper == nil || d.Write == nil || d.Stage == nil || d.Unstage == nil ||
		d.Conf == nil || d.Random == nil || d.Now == nil || d.Audit == nil || d.Event == nil {
		return nil, errors.New("telegram area: every part is needed")
	}
	return &Area{d: d, last: map[string]time.Time{}}, nil
}

func tokenOK(s string) bool {
	t, ok := secret.NewToken([]byte(s))
	t.Wipe()
	return ok
}

// Register adds the routes. Every route is the owner's.
func (a *Area) Register(r Registrar) error {
	post := func(id, p string, h server.Handler, b ...server.Field) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: p, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody, Body: b, Handler: h}
	}
	for _, rt := range []server.Route{
		{ID: RouteState, Method: http.MethodGet, Pattern: "/api/telegram", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveState},
		post(RouteRefresh, "/api/telegram/refresh", a.serveAsk(botact.ActStatus)),
		post(RouteSave, "/api/telegram/save", a.serveSave,
			server.Field{Name: "token", Kind: server.KindStr, Max: tokenMax, Check: tokenOK},
			server.Field{Name: "language", Kind: server.KindEnum, Required: true, Enum: secret.Languages()},
			server.Field{Name: "name", Kind: server.KindStr, Required: true, Min: 1, Max: nameMax, Check: secret.ValidName},
			server.Field{Name: "notify_speed", Kind: server.KindEnum, Required: true, Enum: []string{secret.NotifyAll, secret.NotifyFailed, secret.NotifyNone}},
			server.Field{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}),
		post(RoutePair, "/api/telegram/pair", a.serveLimited(botact.ActPair)),
		post(RouteConfirm, "/api/telegram/confirm", a.serveConfirm,
			server.Field{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}),
		post(RouteRemove, "/api/telegram/remove", a.serveRemove,
			server.Field{Name: "slot", Kind: server.KindInt, Required: true, Min: 0, Max: botact.MaxChats - 1},
			server.Field{Name: "tail", Kind: server.KindStr, Required: true, Min: 4, Max: 4, Check: botact.TailOK}),
		post(RouteTest, "/api/telegram/test", a.serveLimited(botact.ActTest)),
		post(RouteService, "/api/telegram/service", a.serveService,
			server.Field{Name: "state", Kind: server.KindEnum, Required: true, Enum: []string{botact.ActStart, botact.ActStop}}),
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// StateView is the page's record. Status and Last are absent until the helper published them.
type StateView struct {
	Helper   string         `json:"helper"` // ok, missing
	Status   *botact.Status `json:"status,omitempty"`
	Last     *botact.Result `json:"last,omitempty"`
	Cooldown int64          `json:"cooldown_s"`
	Now      int64          `json:"now"`
}

func (a *Area) helper() string {
	if a.d.Helper() {
		return "ok"
	}
	return "missing"
}

func (a *Area) serveState(*server.Request) server.Answer {
	v := StateView{Helper: a.helper(), Cooldown: int64(Cooldown / time.Second), Now: a.d.Now().Unix()}
	if s, err := a.d.Status(); err == nil {
		v.Status = &s
	}
	if r, err := a.d.Result(); err == nil {
		v.Last = &r
	}
	return server.Answer{Body: v}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

// ask writes the request after the helper's own check; the answer names its id.
func (a *Area) ask(w botact.Want) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	var p [8]byte
	if err := a.d.Random(p[:]); err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	w.ID, w.At = hex.EncodeToString(p[:]), a.d.Now().Unix()
	b, _ := json.Marshal(w)
	if _, err := botact.ParseWant(b); err != nil {
		return refuse(server.CodeInvalid, "request refused")
	}
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	if w.Action != botact.ActStatus {
		a.d.Audit(auditPrefix+w.Action, nil)
		a.d.Event(EventPrefix + w.Action)
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": w.ID}}
}

func (a *Area) serveAsk(action string) server.Handler {
	return func(*server.Request) server.Answer { return a.ask(botact.Want{Action: action}) }
}

// serveLimited asks for a pairing or a test message at most once per Cooldown.
func (a *Area) serveLimited(action string) server.Handler {
	return func(*server.Request) server.Answer {
		a.mu.Lock()
		now := a.d.Now()
		if prev, ok := a.last[action]; ok && now.Sub(prev) < Cooldown {
			a.mu.Unlock()
			wait := int64((Cooldown - now.Sub(prev) + time.Second - 1) / time.Second)
			return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "asked a moment ago", RetryAfterS: wait}}
		}
		a.last[action] = now
		a.mu.Unlock()
		if action == botact.ActPair {
			return a.askPair()
		}
		return a.ask(botact.Want{Action: action})
	}
}

// askPair makes the owner's one-time code (package BOT-LIVE) and asks the helper to look for
// the one chat that sends it; the answer shows the code and its end. Only the owner sees it:
// the route is the owner's, and the code is not kept or shown again.
func (a *Area) askPair() server.Answer {
	code, err := a.code()
	if err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	ans := a.ask(botact.Want{Action: botact.ActPair, Code: code})
	if body, ok := ans.Body.(map[string]any); ok && ans.Err == nil {
		body["code"], body["until"] = code, a.d.Now().Unix()+botact.CodeLife
	}
	return ans
}

// code is CodeLen signs of CodeAlphabet from the kernel's random, without bias (a byte beyond
// the largest multiple of the alphabet is drawn again).
func (a *Area) code() (string, error) {
	n := len(secret.CodeAlphabet)
	limit := 256 - 256%n
	out := make([]byte, 0, secret.CodeLen)
	var p [32]byte
	for len(out) < secret.CodeLen {
		if err := a.d.Random(p[:]); err != nil {
			return "", err
		}
		for _, c := range p {
			if int(c) < limit && len(out) < secret.CodeLen {
				out = append(out, secret.CodeAlphabet[int(c)%n])
			}
		}
	}
	return string(out), nil
}

// serveConfirm adds the chat that sent the code: the owner's password again, as for a save.
func (a *Area) serveConfirm(r *server.Request) server.Answer {
	if e := wg.LoginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	return a.ask(botact.Want{Action: botact.ActConfirm})
}

// serveRemove takes a chat off the list by its place and last digits as the page showed them.
func (a *Area) serveRemove(r *server.Request) server.Answer {
	return a.ask(botact.Want{Action: botact.ActRemove, Slot: int(r.Body.Int("slot")), Tail: r.Body.Str("tail")})
}

func (a *Area) serveService(r *server.Request) server.Answer {
	state := r.Body.Str("state")
	if !slices.Contains([]string{botact.ActStart, botact.ActStop}, state) {
		return refuse(server.CodeInvalid, "start or stop")
	}
	return a.ask(botact.Want{Action: state})
}

// serveSave checks the password, keeps nmbd's bot settings in step, stages a new token in its
// own file and asks the helper to store it.
func (a *Area) serveSave(r *server.Request) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	if e := wg.LoginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	w := botact.Want{Action: botact.ActSave, Language: r.Body.Str("language"), Name: r.Body.Str("name"), NotifySpeed: r.Body.Str("notify_speed")}
	if !botact.FieldsOK(w.Language, w.Name, w.NotifySpeed) {
		return refuse(server.CodeInvalid, "a setting the bot does not take")
	}
	if err := a.d.Conf(w.Language, w.Name, w.NotifySpeed); err != nil {
		return refuse(server.CodeUnavailable, "the bot settings could not be written")
	}
	if tok := r.Body.Str("token"); tok != "" {
		b := []byte(tok)
		err := a.d.Stage(b)
		clear(b)
		if err != nil {
			a.d.Unstage()
			return refuse(server.CodeUnavailable, "the token could not be handed over")
		}
		w.Token = true
	}
	ans := a.ask(w)
	if ans.Err != nil {
		a.d.Unstage()
	}
	return ans
}
