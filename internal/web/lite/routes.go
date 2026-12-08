package lite

import (
	"bufio"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// The route table (package S-01r, brief 4.5): every address the server answers, its method and
// whether it is open without a session. Open are only the login page, the login itself and the
// hashed static files (code, styles and texts: no data of the box). Everything else, every page
// and every /api/ address including the live stream, answers 401 without a live session. A
// test walks the whole table. A POST's body is bounded per entry (package RT-WEB-2, brief D7):
// the limit is known before the body is read, and an entry without one takes no body.

const (
	methodGet  = "GET" // GET and HEAD
	methodPost = "POST"
	loginPath  = "/login"
	// sessionCookie is the Set-Cookie of a new session; the value and Max-Age are added. There
	// is no Secure flag: this server speaks plain HTTP (brief S-01r D5).
	sessionCookie = "; Path=/; HttpOnly; SameSite=Strict; Max-Age="
	clearCookie   = "Set-Cookie: " + CookieName + "=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0\r\n"
)

// exchange is one request on its connection.
type exchange struct {
	c         net.Conn
	br        *bufio.Reader // the connection's reader: a streamed body is read from it
	w         *bufio.Writer
	req       request
	stopWrite func() bool
}

type routeEntry struct {
	path   string // exact, or with prefix a leading part
	prefix bool
	method string
	open   bool // answered without a session
	body   int  // the largest body of a POST; 0: a body is refused
	stream bool // the route reads its body from the connection itself (up to body bytes)
	serve  func(s *Server, x exchange) (streamed bool)
}

// routes are tried in order; the last one takes every other address (the pages).
func routes() []routeEntry {
	return []routeEntry{
		{path: loginPath, method: methodGet, open: true, serve: (*Server).loginPage},
		{path: "/api/login", method: methodPost, open: true, body: maxBody, serve: (*Server).login},
		{path: "/api/logout", method: methodPost, serve: (*Server).logout},
		{path: "/api/session", method: methodGet, serve: (*Server).session},
		{path: "/api/status", method: methodGet, serve: func(s *Server, x exchange) bool { s.status(x.w, x.req); return false }},
		{path: "/api/outages", method: methodGet, serve: (*Server).outages},
		{path: "/api/history", method: methodGet, serve: func(s *Server, x exchange) bool { s.history(x.w, x.req); return false }},
		{path: "/api/settings", method: methodGet, serve: plainAction(ActionSettings)},
		{path: "/api/settings/save", method: methodPost, body: maxSaveBody, serve: (*Server).settingsSave},
		{path: "/api/settings/reset", method: methodPost, body: maxResetBody, serve: (*Server).settingsReset},
		{path: "/api/speed/run", method: methodPost, serve: plainAction(ActionRun)},
		{path: "/api/speed/stop", method: methodPost, serve: plainAction(ActionStop)},
		{path: "/api/system", method: methodGet, serve: plainAction(ActionSystem)},
		{path: "/api/system/firmware/prepare", method: methodPost, body: maxSaveBody, serve: passwordForm(ActionFwPrepare, []string{"size", "sig"})},
		{path: "/api/system/firmware/upload", method: methodPost, body: MaxUpload, stream: true, serve: (*Server).upload},
		{path: "/api/system/firmware/flash", method: methodPost, body: maxResetBody, serve: passwordForm(ActionFwFlash, nil)},
		{path: "/api/system/firmware/cancel", method: methodPost, serve: plainAction(ActionFwCancel)},
		{path: "/api/system/factory-reset", method: methodPost, body: maxResetBody, serve: passwordForm(ActionFactory, []string{"word"})},
		{path: "/api/speed/results", method: methodGet, serve: func(s *Server, x exchange) bool { s.results(x.w, x.req); return false }},
		{path: "/api/router", method: methodGet, serve: routerPlain(RouterShow)},
		{path: "/api/router/apply", method: methodPost, body: maxSaveBody, serve: (*Server).routerApply},
		{path: "/api/router/confirm", method: methodPost, serve: routerPlain(RouterConfirm)},
		{path: "/api/stream", method: methodGet, serve: func(s *Server, x exchange) bool { return s.stream(x.c, x.w, x.req, x.stopWrite) }},
		{path: apiPrefix, prefix: true, method: methodGet, serve: func(_ *Server, x exchange) bool { writeError(x.w, x.req, errNotFound); return false }},
		{path: assetPrefix, prefix: true, method: methodGet, open: true, serve: func(s *Server, x exchange) bool { s.asset(x.w, x.req); return false }},
		{path: "/", prefix: true, method: methodGet, serve: func(s *Server, x exchange) bool { s.shell(x.w, x.req, 0); return false }},
	}
}

// bodyLimit is the largest body a POST to path may carry, and whether its route reads it itself.
func (s *Server) bodyLimit(path string) (int, bool) {
	e := lookup(s.routes, path)
	return e.body, e.stream
}

//go:noinline
func lookup(table []routeEntry, path string) routeEntry {
	for _, e := range table {
		if e.path == path || e.prefix && strings.HasPrefix(path, e.path) {
			return e
		}
	}
	return table[len(table)-1]
}

// route answers one request; true: the connection became a stream and is finished. stopWrite
// ends the caller's write timer (a stream has its own, per write). The order of the checks:
// the Host (DNS rebinding), the method, the Origin of a POST (CSRF), the session.
func (s *Server) route(c net.Conn, br *bufio.Reader, w *bufio.Writer, req request, stopWrite func() bool) (streamed bool) {
	e := lookup(s.routes, req.path)
	switch {
	case !hostOK(req.host):
		writeError(w, req, errMisdirected)
	case (e.method == methodPost) != req.post:
		s.notice(NoticeBadRequest)
		writeMethod(w, req, e.method)
	case req.post && !originOK(req):
		s.notice(NoticeBadRequest)
		writeError(w, req, errOrigin)
	case !e.open && !s.cfg.Auth.Check(req.token):
		s.unauthorized(w, req)
	default:
		return e.serve(s, exchange{c: c, br: br, w: w, req: req, stopWrite: stopWrite})
	}
	return false
}

func writeMethod(w *bufio.Writer, req request, method string) {
	if method == methodPost {
		body := `{"code":"method_not_allowed","key":"error.bad_request"}`
		write(w, req, answer{status: 405, text: "Method Not Allowed", ctype: typeJSON, cache: cacheNever, extra: "Allow: POST\r\n", body: []byte(body)})
		return
	}
	writeError(w, req, errMethodNotAllowed)
}

// originOK (brief S-01r 4.6): a POST must carry an Origin that is this server's own,
// "http://" and the Host it was sent to; none, "null" or any other is refused.
func originOK(req request) bool {
	return req.originSeen && req.origin == "http://"+req.host
}

// unauthorized: 401 with the error body below /api/, the shell (which shows the login) for a
// page.
func (s *Server) unauthorized(w *bufio.Writer, req request) {
	if strings.HasPrefix(req.path, apiPrefix) {
		writeError(w, req, errLoginRequired)
		return
	}
	s.shell(w, req, errLoginRequired.status)
}

func (s *Server) loginPage(x exchange) bool {
	s.shell(x.w, x.req, 0)
	return false
}

func (s *Server) session(x exchange) bool {
	write(x.w, x.req, answer{status: 204, text: "No Content", cache: cacheNever})
	return false
}

func (s *Server) outages(x exchange) bool {
	if s.cfg.Source.Outages == nil {
		writeError(x.w, x.req, errUnavailable)
		return false
	}
	writeJSON(x.w, x.req, s.cfg.Source.Outages())
	return false
}

// login checks the form's password (brief S-01r 4.4): a form body with the one field password.
func (s *Server) login(x exchange) bool {
	pw, ok := parseLoginForm(x.req.body)
	clear(x.req.body)
	if !x.req.form || !ok {
		clear(pw)
		writeError(x.w, x.req, errBadReq)
		return false
	}
	peer, err := netip.ParseAddrPort(x.c.RemoteAddr().String())
	if err != nil {
		clear(pw)
		writeError(x.w, x.req, errBadReq)
		return false
	}
	ans := s.cfg.Auth.Login(peer.Addr(), pw)
	clear(pw)
	if ans.Result != LoginOK {
		e, wait := loginRefusal(ans.Result, &errLoginFailed)
		refuse(x.w, &x.req, e, wait, ans.Retry)
		return false
	}
	cookie := "Set-Cookie: " + CookieName + "=" + ans.Token + sessionCookie + strconv.FormatInt(int64(ans.MaxAge/time.Second), 10) + "\r\n"
	write(x.w, x.req, answer{status: 204, text: "No Content", cache: cacheNever, extra: cookie})
	return false
}

func writeRetry(w *bufio.Writer, req request, e apiError, retry time.Duration) {
	secs := max(int64((retry+time.Second-1)/time.Second), 1)
	body := `{"code":"` + e.Code + `","key":"` + e.Key + `","retry_s":` + strconv.FormatInt(secs, 10) + `}`
	write(w, req, answer{status: e.status, text: e.text, ctype: typeJSON, cache: cacheNever,
		extra: "Retry-After: " + strconv.FormatInt(secs, 10) + "\r\n", body: []byte(body)})
}

func (s *Server) logout(x exchange) bool {
	s.cfg.Auth.Logout(x.req.token)
	write(x.w, x.req, answer{status: 204, text: "No Content", cache: cacheNever, extra: clearCookie})
	return false
}

func unhex(v []byte, i int) (byte, bool) {
	if i >= len(v) {
		return 0, false
	}
	switch c := v[i]; {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
