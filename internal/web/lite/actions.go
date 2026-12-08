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
	// Do does one action of a session.
	Do(r ActionRequest) ActionAnswer
}

// The actions: the answer of GET /api/settings; a change of the given settings (the daemon may
// make the fields' values their canonical texts) and the removal of every setting made from
// the page, both with the password check; the start of a speed test and the stop of the tests
// the page started.
const (
	ActionSettings = iota
	ActionSave
	ActionReset
	ActionRun
	ActionStop
	// The system actions (package RTUI2), all after ActionStop: the daemon must check them
	// before the speed actions' switch. ActionSystem is the answer of GET /api/system (the
	// helper's state); prepare (fields size, sig), flash and the factory reset (field word) have
	// the password check, cancel has none (it only undoes).
	ActionSystem
	ActionFwPrepare
	ActionFwFlash
	ActionFwCancel
	ActionFactory
)

// ActionRequest is one action as the daemon gets it. Session is a number that stands for the
// request's session (fix round 3: the daemon gives every session its own share of the requests
// it serves); it is a hash of the session's token, never the token, and it is in no log line
// and no record. Fields and Confirm go with ActionSave, Confirm with ActionReset.
type ActionRequest struct {
	Kind    int
	Session uint64
	Fields  []Field
	Confirm Confirm
}

// sessionKey is the number of a session for ActionRequest (FNV-1a, 64 bit, of the token).
func sessionKey(token string) uint64 {
	h := uint64(14695981039346656037)
	for i := range len(token) {
		h = (h ^ uint64(token[i])) * 1099511628211
	}
	return h
}

// ActionAnswer is the outcome of one action: accepted (Code "") with a JSON body, or refused
// with one of the Act* codes, or with the login's answer of a failed Confirm.
type ActionAnswer struct {
	_    [0]func() // not comparable: no equality code is generated for it (the router build's size)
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
	ActWrongState    = "wrong_state"    // the system helper is not in the state the action needs (RTUI2)
)

const (
	passwordField = "password"
	// the body limits of the routes (brief D7)
	maxSaveBody  = 1024
	maxResetBody = 512
	// maxFormFields bounds the fields of one form.
	maxFormFields = 10
)

// actionErrs gives each refusal code its answer (read, never written). A queue_full is answered
// as 409 busy, a bad form and an action that cannot be done as the server's own bad_request and
// unavailable.
var actionErrs = [...]apiError{
	{403, "Forbidden", ActActionsOff, "error.actions_off"},
	{429, "Too Many Requests", ActRateLimited, "error.rate_limited"},
	{429, "Too Many Requests", ActBusy, "error.busy"},
	{400, "Bad Request", ActInvalid, "error.setting_invalid"},
	{503, "Service Unavailable", ActNoStick, "error.no_data_stick"},
	{503, "Service Unavailable", ActStoreFailed, "error.unavailable"},
	{409, "Conflict", ActAlreadyAsked, "error.already_asked"},
	{409, "Conflict", ActNotConfigured, "error.not_configured"},
	{400, "Bad Request", ActBadForm, "error.bad_request"},
	{409, "Conflict", ActWrongState, "error.wrong_state"},
	{409, "Conflict", ActBusy, "error.busy"}, // the last one: ActQueueFull's
}

// actionError is the answer of a refusal code; a code without one is unavailable.
func actionError(code string) *apiError {
	if code == ActQueueFull {
		return &actionErrs[len(actionErrs)-1]
	}
	for i := range actionErrs {
		if actionErrs[i].Code == code {
			return &actionErrs[i]
		}
	}
	return &errUnavailable
}

// errReauthFailed: the session is live and the password of a settings change is wrong. It is
// not login_required: the page keeps its session and shows the message at the form.
var errReauthFailed = apiError{401, "Unauthorized", "reauth_failed", "error.reauth_failed"}

// writeAction writes an action's answer.
func writeAction(w *bufio.Writer, req *request, a *ActionAnswer) {
	var e *apiError
	wait, retry := a.Retry > 0, a.Retry
	ans := answer{status: 200, text: "OK", ctype: typeJSON, cache: cacheNever}
	var err error
	switch {
	case a.Login != nil:
		e, wait = loginRefusal(a.Login.Result, &errReauthFailed)
		retry = a.Login.Retry
	case a.Code == ActInvalid:
		// the field and the code that refused its value have a code's form: no escaping is needed
		e = actionError(a.Code)
		ans.status, ans.text = e.status, e.text
		ans.body = []byte(`{"code":"` + e.Code + `","key":"` + e.Key + `","field":"` + code(a.Field) + `","reason":"` + code(a.Reason) + `"}`)
	case a.Code != "":
		e = actionError(a.Code)
	default:
		if a.Accepted == ActAccepted {
			ans.status, ans.text = ActAccepted, "Accepted"
		}
		ans.body, err = json.Marshal(a.Body)
	}
	switch {
	case err != nil:
		e, wait = &errUnavailable, false
	case ans.body != nil:
		write(w, *req, ans)
		return
	}
	refuse(w, req, e, wait, retry)
}

// refuse writes an error; wait: with when to ask again.
//
//go:noinline
func refuse(w *bufio.Writer, req *request, e *apiError, wait bool, retry time.Duration) {
	if wait {
		writeRetry(w, *req, *e, retry)
		return
	}
	writeError(w, *req, *e)
}

// loginRefusal is the error of a password check that was not LoginOK, and whether it names a
// wait; failed is the error of a wrong password (the login's own, or the re-check's).
func loginRefusal(result string, failed *apiError) (e *apiError, wait bool) {
	switch result {
	case LoginFailed:
		return failed, false
	case LoginLocked:
		return &errLoginLocked, true
	case LoginBusy:
		return &errLoginBusy, true
	case LoginNoLogin:
		return &errNoLogin, false
	case LoginNoSession:
		return &errLoginRequired, false
	}
	return &errUnavailable, false
}

// actions is the daemon's Actions, or a 404 written when the build has none.
func (s *Server) actions(x *exchange) Actions {
	if s.cfg.Actions == nil {
		refuse(x.w, &x.req, &errNotFound, false, 0)
	}
	return s.cfg.Actions
}

// plainAction serves one of the actions that take no body.
func plainAction(which int) func(s *Server, x exchange) bool {
	return func(s *Server, x exchange) bool {
		if a := s.actions(&x); a != nil {
			ans := a.Do(ActionRequest{Kind: which, Session: sessionKey(x.req.token)})
			writeAction(x.w, &x.req, &ans)
		}
		return false
	}
}

// settingsSave and settingsReset read the form, keep the password to themselves and hand the
// daemon the fields and the password check.
func (s *Server) settingsSave(x exchange) bool {
	if a := s.actions(&x); a != nil {
		return s.form(x, a, ActionSave, a.Fields())
	}
	return false
}

func (s *Server) settingsReset(x exchange) bool {
	if a := s.actions(&x); a != nil {
		return s.form(x, a, ActionReset, nil)
	}
	return false
}

// passwordForm serves an action whose form has the password and the fixed fields (RTUI2).
func passwordForm(kind int, fields []string) func(s *Server, x exchange) bool {
	return func(s *Server, x exchange) bool {
		if a := s.actions(&x); a != nil {
			return s.form(x, a, kind, fields)
		}
		return false
	}
}

// form reads a form of the password and fields, and hands the daemon the fields and the
// password check.
func (s *Server) form(x exchange, a Actions, kind int, extra []string) bool {
	names := append([]string{passwordField}, extra...)
	form, ok := parseForm(x.req.body, names)
	clear(x.req.body)
	defer clearForm(form)
	peer, err := netip.ParseAddrPort(x.c.RemoteAddr().String())
	var pw []byte
	var fields []Field
	for _, f := range form {
		if f.name == passwordField {
			pw = f.value
		} else {
			fields = append(fields, Field{Name: f.name, Value: string(f.value)})
		}
	}
	if !x.req.form || !ok || err != nil || len(pw) == 0 {
		refuse(x.w, &x.req, &errBadReq, false, 0)
		return false
	}
	r := ActionRequest{Kind: kind, Session: sessionKey(x.req.token), Fields: fields}
	r.Confirm = func() LoginAnswer { return s.cfg.Auth.Confirm(peer.Addr(), x.req.token, pw) }
	ans := a.Do(r)
	writeAction(x.w, &x.req, &ans)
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
