package lite

import (
	"bufio"
	"encoding/json"
	"net/netip"
	"slices"
	"time"
)

// The actions of the pages (package RT-WEB-2, brief docs/briefs/RT-WEB-2.md D7): start and stop
// a speed test, read and change the speed settings. The server only parses and formats: every
// route needs a session, every POST its own Origin (routes.go), the body is bounded per route
// before it is read (request.go), a form's field names come from a fixed list. What an action
// does, whether root's file allows it and how often it may be asked is the daemon's (Actions).

// Field is one checked field of a settings form: a name of Actions.Fields and its decoded value
// (no control character).
type Field struct {
	Name, Value string
}

// Confirm checks the request's password field again for its session (Auth.Confirm); the daemon
// calls it at most once per request, after every cheaper check passed.
type Confirm func() LoginAnswer

// Actions is what the daemon lets the pages do; nil: the action routes answer 404. Every call
// must be safe from any goroutine and must not wait for the daemon's loop.
type Actions interface {
	// Fields are the names of the settings form's fields (the password's is not one of them).
	Fields() []string
	// Settings is the answer of GET /api/settings.
	Settings() ActionAnswer
	// Save changes the given settings; Reset removes every setting made from the page.
	Save(fields []Field, confirm Confirm) ActionAnswer
	Reset(confirm Confirm) ActionAnswer
	// Run starts a speed test; Stop cancels the tests the page started.
	Run() ActionAnswer
	Stop() ActionAnswer
}

// ActionAnswer is the outcome of one action: accepted (Code "") with a JSON body, or refused
// with one of the Act* codes, or with the login's answer of a failed Confirm.
type ActionAnswer struct {
	Code string
	// Accepted is the status of an accepted action: 0 is 200; ActAccepted (202) for a started test.
	Accepted int
	Body     any
	// Field and Reason go with ActInvalid: the form's field and the code that refused its value.
	Field, Reason string
	// Retry goes with ActRateLimited: when to ask again.
	Retry time.Duration
	// Login is the answer of a Confirm that was not LoginOK.
	Login *LoginAnswer
}

// ActAccepted is the status of an action that was taken and is not finished (a queued test).
const ActAccepted = 202

// The refusal codes of an action; each has one status and one text key (actionErrors).
const (
	ActActionsOff    = "actions_off"    // root's file does not allow it
	ActRateLimited   = "rate_limited"   // asked too often
	ActBusy          = "busy"           // another action is in work, or the runner's queue is full
	ActInvalid       = "invalid"        // a field's value is refused
	ActBadForm       = "bad_request"    // no field to change
	ActNoStick       = "no_data_stick"  // the page's settings live on the data stick only
	ActStoreFailed   = "store_failed"   // the write failed
	ActAlreadyAsked  = "already_asked"  // a test the page started is not done
	ActNotConfigured = "not_configured" // no test server is set
	ActUnavailable   = "unavailable"    // no runner, or it is stopped
	ActQueueFull     = "queue_full"     // the runner's queue is full (answered 409 busy)
)

const (
	passwordField = "password"
	// the body limits of the routes (brief D7)
	maxSaveBody  = 1024
	maxResetBody = 512
	// maxFormFields bounds the fields of one form.
	maxFormFields = 10
)

// actionErrors gives each refusal code its answer; ActBadForm and ActUnavailable are the
// server's own bad_request and unavailable.
func actionErrors() []apiError {
	return []apiError{
		{403, "Forbidden", ActActionsOff, "error.actions_off"},
		{429, "Too Many Requests", ActRateLimited, "error.rate_limited"},
		{429, "Too Many Requests", ActBusy, "error.busy"},
		{400, "Bad Request", ActInvalid, "error.setting_invalid"},
		{503, "Service Unavailable", ActNoStick, "error.no_data_stick"},
		{503, "Service Unavailable", ActStoreFailed, "error.unavailable"},
		{409, "Conflict", ActAlreadyAsked, "error.already_asked"},
		{409, "Conflict", ActNotConfigured, "error.not_configured"},
		errBadReq, errUnavailable,
	}
}

// actionError is the answer of a refusal code; a code without one is unavailable.
func actionError(code string) apiError {
	if code == ActQueueFull {
		return apiError{409, "Conflict", ActBusy, "error.busy"}
	}
	for _, e := range actionErrors() {
		if e.Code == code {
			return e
		}
	}
	return errUnavailable
}

// errReauthFailed: the session is live and the password of a settings change is wrong. It is
// not login_required: the page keeps its session and shows the message at the form.
var errReauthFailed = apiError{401, "Unauthorized", "reauth_failed", "error.reauth_failed"}

// invalidBody is the error body of a refused field.
type invalidBody struct {
	Code   string `json:"code"`
	Key    string `json:"key"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// writeAction writes an action's answer.
func writeAction(w *bufio.Writer, req request, a ActionAnswer) {
	switch {
	case a.Login != nil:
		writeLoginRefusal(w, req, *a.Login, errReauthFailed)
	case a.Code == "":
		body, err := json.Marshal(a.Body)
		if err != nil {
			writeError(w, req, errUnavailable)
			return
		}
		ans := answer{status: 200, text: "OK", ctype: typeJSON, cache: cacheNever, body: body}
		if a.Accepted == ActAccepted {
			ans.status, ans.text = ActAccepted, "Accepted"
		}
		write(w, req, ans)
	default:
		e := actionError(a.Code)
		switch {
		case a.Code == ActInvalid:
			body, _ := json.Marshal(invalidBody{Code: e.Code, Key: e.Key, Field: code(a.Field), Reason: code(a.Reason)})
			write(w, req, answer{status: e.status, text: e.text, ctype: typeJSON, cache: cacheNever, body: body})
		case a.Retry > 0:
			writeRetry(w, req, e, a.Retry)
		default:
			writeError(w, req, e)
		}
	}
}

// writeLoginRefusal writes the answer of a password check that was not LoginOK; failed is the
// error of a wrong password (the login's own, or the re-check's).
func writeLoginRefusal(w *bufio.Writer, req request, ans LoginAnswer, failed apiError) {
	switch ans.Result {
	case LoginFailed:
		writeError(w, req, failed)
	case LoginLocked:
		writeRetry(w, req, errLoginLocked, ans.Retry)
	case LoginBusy:
		writeRetry(w, req, errLoginBusy, ans.Retry)
	case LoginNoLogin:
		writeError(w, req, errNoLogin)
	case LoginNoSession:
		writeError(w, req, errLoginRequired)
	default:
		writeError(w, req, errUnavailable)
	}
}

// actions is the daemon's Actions, or a 404 written when the build has none.
func (s *Server) actions(x exchange) Actions {
	if s.cfg.Actions == nil {
		writeError(x.w, x.req, errNotFound)
	}
	return s.cfg.Actions
}

// The actions without a body.
const (
	actSettings = iota
	actRun
	actStop
)

// plainAction serves one of the actions that take no body.
func plainAction(which int) func(s *Server, x exchange) bool {
	return func(s *Server, x exchange) bool {
		a := s.actions(x)
		if a == nil {
			return false
		}
		var ans ActionAnswer
		switch which {
		case actRun:
			ans = a.Run()
		case actStop:
			ans = a.Stop()
		default:
			ans = a.Settings()
		}
		writeAction(x.w, x.req, ans)
		return false
	}
}

// settingsSave and settingsReset read the form, keep the password to themselves and hand the
// daemon the fields and the password check.
func (s *Server) settingsSave(x exchange) bool  { return s.settingsForm(x, true) }
func (s *Server) settingsReset(x exchange) bool { return s.settingsForm(x, false) }

func (s *Server) settingsForm(x exchange, save bool) bool {
	a := s.actions(x)
	if a == nil {
		return false
	}
	names := []string{passwordField}
	if save {
		names = append(names, a.Fields()...)
	}
	form, ok := parseForm(x.req.body, names)
	clear(x.req.body)
	defer clearForm(form)
	peer, err := netip.ParseAddrPort(x.c.RemoteAddr().String())
	at := slices.IndexFunc(form, func(f formField) bool { return f.name == passwordField })
	if !x.req.form || !ok || err != nil || at < 0 || len(form[at].value) == 0 {
		writeError(x.w, x.req, errBadReq)
		return false
	}
	confirm := func() LoginAnswer { return s.cfg.Auth.Confirm(peer.Addr(), x.req.token, form[at].value) }
	if !save {
		writeAction(x.w, x.req, a.Reset(confirm))
		return false
	}
	fields := make([]Field, 0, len(form))
	for i, f := range form {
		if i != at {
			fields = append(fields, Field{Name: f.name, Value: string(f.value)})
		}
	}
	writeAction(x.w, x.req, a.Save(fields, confirm))
	return false
}

// formField is one field of a form body; the value's bytes are the parser's own.
type formField struct {
	name  string
	value []byte
}

func clearForm(form []formField) {
	for _, f := range form {
		clear(f.value)
	}
}

// plainText: no control character (also no line break, so a value can never add a line to a
// file it is written to); the password is not held to it.
func plainText(v []byte) bool {
	for _, c := range v {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// parseForm reads a form body "name=value&name=value": at most maxFormFields fields, every name
// one of names and given once, every value form-decoded ("+" is a space, %XX escapes; a
// malformed escape is refused), a "=" in a value refused, and a control character refused in
// every field but the password. The values are in new slices the caller clears (clearForm), also
// when the form is refused.
func parseForm(body []byte, names []string) ([]formField, bool) {
	var out []formField
	for more := len(body) > 0; more; {
		var part []byte
		part, body, more = cutByte(body, '&')
		name, value, ok := cutByte(part, '=')
		if !ok || len(out) >= maxFormFields || !slices.Contains(names, string(name)) ||
			slices.ContainsFunc(out, func(f formField) bool { return f.name == string(name) }) {
			return out, false
		}
		v, ok := formValue(value)
		out = append(out, formField{name: string(name), value: v})
		if !ok || (string(name) != passwordField && !plainText(v)) {
			return out, false
		}
	}
	return out, len(out) > 0
}

func cutByte(b []byte, sep byte) (before, after []byte, found bool) {
	if i := slices.Index(b, sep); i >= 0 {
		return b[:i], b[i+1:], true
	}
	return b, nil, false
}

// formValue decodes one form value.
func formValue(v []byte) ([]byte, bool) {
	out := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		switch c := v[i]; c {
		case '=':
			return out, false
		case '+':
			out = append(out, ' ')
		case '%':
			hi, ok1 := unhex(v, i+1)
			lo, ok2 := unhex(v, i+2)
			if !ok1 || !ok2 {
				return out, false
			}
			out = append(out, hi<<4|lo)
			i += 2
		default:
			out = append(out, c)
		}
	}
	return out, true
}

// parseLoginForm is the login's own rule on parseForm: the one field password, not empty. The
// value's bytes are returned in a new slice the caller clears.
func parseLoginForm(body []byte) ([]byte, bool) {
	form, ok := parseForm(body, []string{passwordField})
	if !ok || len(form) != 1 || len(form[0].value) == 0 {
		clearForm(form)
		return nil, false
	}
	return form[0].value, true
}
