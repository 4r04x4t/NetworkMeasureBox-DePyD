//go:build !router

// Package mailweb is the report mail of the general build's web API (package GAPS-5; Python's
// nmb/report/smtp.py): the mail server settings, a test mail and the ISP fault dossier sent by
// mail (a text summary, the HTML dossier and the ping CSV). Every route is the owner's; saving
// asks for the password again. The mail password is a secret: never sent back, kept when the
// page sends the __KEEP_CURRENT__ mark or nothing. A send runs in the background (it may take
// up to a minute), one at a time, at most once per Cooldown and MaxPerDay a day; each writes
// one events row (the outcome and the number of recipients, never an address).
package mailweb

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/mail"
	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
)

// Route ids, limits and fixed words.
const (
	RouteState = "mail.get"
	RouteSave  = "mail.save"
	RouteTest  = "mail.test"
	RouteSend  = "mail.send"
	KeepMark   = "__KEEP_CURRENT__"
	memberPW   = "current_password"
	maxBody    = 4096
	maxSecret  = 256 // smtp.password maxlen
	// Cooldown is the least time between two sends; MaxPerDay bounds the sends of 24 hours.
	Cooldown  = 60 * time.Second
	MaxPerDay = 20
	// EventSource is the events row's source (Python's "report").
	EventSource = "report"
	EventSent   = "email_dispatched"
	EventFailed = "email_failed"
	auditPrefix = "web_mail_"
)

// Config is the mail server's settings without the password.
type Config struct {
	Host string   `json:"host"`
	Port int      `json:"port"`
	From string   `json:"from"`
	To   []string `json:"to"`
	User string   `json:"user"`
}

// Report is one window's dossier made for the mail.
type Report struct {
	Subject, Text     string
	HTML, CSV         []byte
	HTMLName, CSVName string
}

// Deps are the area's outside parts.
type Deps struct {
	Load func() (Config, error)
	// Save stores c; password nil keeps the stored one, empty clears it.
	Save     func(c Config, password []byte) error
	Password func() ([]byte, error)
	// Report makes the dossier of the window ending now in lang.
	Report func(ctx context.Context, window time.Duration, lang string) (Report, error)
	Send   func(ctx context.Context, s mail.Server, from string, to []string, raw []byte) error
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
	Event  func(kind, severity string, params map[string]any)
	// Langs are the dossier's languages; Window checks a window ("24h", "7d").
	Langs  []string
	Window func(string) (time.Duration, bool)
}

// Last is the last send's outcome.
type Last struct {
	ID      string `json:"id"`
	Action  string `json:"action"`            // test, send
	Outcome string `json:"outcome,omitempty"` // running, ok, failed
	Reason  string `json:"reason,omitempty"`
	Sent    int    `json:"sent,omitempty"`
	At      int64  `json:"at"`
}

// Area is the report mail page part.
type Area struct {
	d     Deps
	mu    sync.Mutex
	last  *Last
	sends []time.Time
	bg    context.Context
}

// New makes the area; bg ends the background sends.
func New(bg context.Context, d Deps) (*Area, error) {
	if bg == nil || d.Load == nil || d.Save == nil || d.Password == nil || d.Report == nil || d.Send == nil || d.Random == nil ||
		d.Now == nil || d.Audit == nil || d.Event == nil || len(d.Langs) == 0 || d.Window == nil {
		return nil, errors.New("mail area: every part is needed")
	}
	return &Area{d: d, bg: bg}, nil
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

func checkOK(f func(string) error) func(string) bool {
	return func(s string) bool { return f(s) == nil }
}

// Register adds the owner's routes.
func (a *Area) Register(r Registrar) error {
	post := func(id, p string, h server.Handler, b ...server.Field) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: p, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody, Body: b, Handler: h}
	}
	for _, rt := range []server.Route{
		{ID: RouteState, Method: http.MethodGet, Pattern: "/api/mail", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveState},
		post(RouteSave, "/api/mail/save", a.serveSave,
			server.Field{Name: "host", Kind: server.KindStr, Required: true, Min: 1, Max: mail.MaxHost, Check: checkOK(mail.CheckHost)},
			server.Field{Name: "port", Kind: server.KindInt, Required: true, Min: 1, Max: 65535},
			server.Field{Name: "from", Kind: server.KindStr, Required: true, Min: 3, Max: mail.MaxAddr, Check: checkOK(mail.CheckAddr)},
			server.Field{Name: "to", Kind: server.KindStr, Required: true, Min: 3, Max: 2600, Check: func(s string) bool { _, err := mail.ParseList(s); return err == nil }},
			server.Field{Name: "user", Kind: server.KindStr, Max: maxSecret},
			server.Field{Name: "password", Kind: server.KindStr, Max: maxSecret},
			server.Field{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}),
		post(RouteTest, "/api/mail/test", a.serveTest),
		post(RouteSend, "/api/mail/send", a.serveSend,
			server.Field{Name: "window", Kind: server.KindStr, Required: true, Min: 2, Max: 5},
			server.Field{Name: "lang", Kind: server.KindEnum, Required: true, Enum: a.d.Langs}),
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// StateView is the page's record.
type StateView struct {
	Config      *Config `json:"config,omitempty"`
	PasswordSet bool    `json:"password_set"`
	Last        *Last   `json:"last,omitempty"`
	CooldownS   int64   `json:"cooldown_s"`
}

func (a *Area) serveState(*server.Request) server.Answer {
	v := StateView{CooldownS: int64(Cooldown / time.Second)}
	if c, err := a.d.Load(); err == nil {
		v.Config = &c
	}
	if p, err := a.d.Password(); err == nil {
		v.PasswordSet = len(p) > 0
		clear(p)
	}
	a.mu.Lock()
	if a.last != nil {
		l := *a.last
		v.Last = &l
	}
	a.mu.Unlock()
	return server.Answer{Body: v}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	if e := wg.LoginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	to, err := mail.ParseList(r.Body.Str("to"))
	if err != nil {
		return refuse(server.CodeInvalid, "a recipient is not a plain address")
	}
	c := Config{Host: r.Body.Str("host"), Port: int(r.Body.Int("port")), From: r.Body.Str("from"), To: to, User: r.Body.Str("user")}
	var pw []byte
	if r.Body.Has("password") && r.Body.Str("password") != KeepMark {
		pw = []byte(r.Body.Str("password"))
		if pw == nil {
			pw = []byte{}
		}
	}
	err = a.d.Save(c, pw)
	clear(pw)
	if err != nil {
		return refuse(server.CodeUnavailable, "the mail settings could not be written")
	}
	a.d.Audit(auditPrefix+"save", nil)
	return server.Answer{Body: map[string]any{"saved": true}}
}

// reserve takes a send slot: none running, Cooldown since the last, MaxPerDay a day.
func (a *Area) reserve(l *Last) *server.Error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.d.Now()
	if a.last != nil && a.last.Outcome == "running" {
		return &server.Error{Code: server.CodeOverloaded, Detail: "a mail is being sent"}
	}
	kept := a.sends[:0]
	for _, t := range a.sends {
		if now.Sub(t) < 24*time.Hour {
			kept = append(kept, t)
		}
	}
	a.sends = kept
	if n := len(a.sends); n > 0 && now.Sub(a.sends[n-1]) < Cooldown {
		wait := int64((Cooldown - now.Sub(a.sends[n-1]) + time.Second - 1) / time.Second)
		return &server.Error{Code: server.CodeRateLimited, Detail: "sent a moment ago", RetryAfterS: wait}
	}
	if len(a.sends) >= MaxPerDay {
		return &server.Error{Code: server.CodeRateLimited, Detail: "the day's mails are used", RetryAfterS: int64((24*time.Hour - now.Sub(a.sends[0])) / time.Second)}
	}
	a.sends = append(a.sends, now)
	l.Outcome, l.At = "running", now.Unix()
	a.last = l
	return nil
}

func (a *Area) finish(l Last) {
	a.mu.Lock()
	a.last = &l
	a.mu.Unlock()
}

// start reserves a slot and runs make and the send in the background.
func (a *Area) start(action string, makeMsg func(ctx context.Context, c Config) (mail.Message, error)) server.Answer {
	c, err := a.d.Load()
	if err != nil || c.Host == "" || c.From == "" || len(c.To) == 0 {
		return refuse(server.CodeNotConfigured, "the mail server is not set")
	}
	var p [8]byte
	if err := a.d.Random(p[:]); err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	l := &Last{ID: hex.EncodeToString(p[:]), Action: action}
	if e := a.reserve(l); e != nil {
		return server.Answer{Err: e}
	}
	a.d.Audit(auditPrefix+action, nil)
	go a.run(*l, c, makeMsg)
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": l.ID}}
}

// run makes the message, sends it, and records the outcome and the events row.
func (a *Area) run(l Last, c Config, makeMsg func(ctx context.Context, c Config) (mail.Message, error)) {
	ctx, cancel := context.WithTimeout(a.bg, 2*mail.Timeout)
	defer cancel()
	l.Reason = a.send(ctx, c, makeMsg)
	l.Outcome = "ok"
	kind, sev := EventSent, "info"
	if l.Reason != "" {
		l.Outcome, kind, sev = "failed", EventFailed, "warning"
	} else {
		l.Sent = len(c.To)
	}
	a.d.Event(kind, sev, map[string]any{"action": l.Action, "recipients": len(c.To), "reason": l.Reason})
	a.finish(l)
}

// send returns "" or the reason it failed.
func (a *Area) send(ctx context.Context, c Config, makeMsg func(ctx context.Context, c Config) (mail.Message, error)) string {
	m, err := makeMsg(ctx, c)
	if err != nil {
		return "report"
	}
	m.From, m.To, m.Date = c.From, c.To, a.d.Now()
	if err := a.d.Random(m.Boundary[:]); err != nil {
		return "internal"
	}
	raw, err := mail.Build(m)
	if errors.Is(err, mail.ErrTooLarge) {
		return "too_large"
	} else if err != nil {
		return "invalid"
	}
	pw, err := a.d.Password()
	if err != nil {
		return "password"
	}
	defer clear(pw)
	return reason(a.d.Send(ctx, mail.Server{Host: c.Host, Port: c.Port, User: c.User, Password: pw}, c.From, c.To, raw))
}

// reason names a send error for the page.
func reason(err error) string {
	for _, r := range []struct {
		err  error
		name string
	}{{nil, ""}, {mail.ErrNoTLS, "no_tls"}, {mail.ErrConnect, "connect"}, {mail.ErrTLS, "tls"}, {mail.ErrAuth, "auth"},
		{mail.ErrRefused, "refused"}, {mail.ErrHost, "invalid"}, {mail.ErrPort, "invalid"}} {
		if errors.Is(err, r.err) {
			return r.name
		}
	}
	return "failed"
}

func (a *Area) serveTest(*server.Request) server.Answer {
	return a.start("test", func(context.Context, Config) (mail.Message, error) {
		return mail.Message{Subject: "NetworkMeasureBox test mail",
			Text: "This test mail shows that the box can send its reports through this mail server.\n"}, nil
	})
}

func (a *Area) serveSend(r *server.Request) server.Answer {
	w, ok := a.d.Window(r.Body.Str("window"))
	if !ok {
		return server.Answer{Err: &server.Error{Code: server.CodeRange, Detail: "the window is 1 h to 31 d",
			Issues: []server.Issue{{Field: "window", Code: server.CodeRange}}}}
	}
	lang := r.Body.Str("lang")
	return a.start("send", func(ctx context.Context, _ Config) (mail.Message, error) {
		rep, err := a.d.Report(ctx, w, lang)
		if err != nil {
			return mail.Message{}, err
		}
		return mail.Message{Subject: rep.Subject, Text: rep.Text, HTML: rep.HTML,
			Attach: []mail.Attachment{{Name: rep.HTMLName, Type: "text/html", Data: rep.HTML}, {Name: rep.CSVName, Type: "text/csv", Data: rep.CSV}}}, nil
	})
}
