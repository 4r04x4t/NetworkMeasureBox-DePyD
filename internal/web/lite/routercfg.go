package lite

import "net/netip"

// The router settings of the page (package RTUI3): Wi-Fi, guest Wi-Fi, WAN, LAN and system of the
// router itself. The server parses and formats only, as for the speed settings (actions.go):
// every route needs a session, a POST its own Origin, a change the password again; the form's
// names come from a fixed list. What is changed, and every check of a value, is the daemon's and
// root's helper's (Router).

// Router is what the daemon lets the page change on the router; nil: the routes answer 404.
type Router interface {
	// Fields are the names of every area's fields ("area" and the password are not among them).
	Fields() []string
	// Do does one request of a session.
	Do(r RouterRequest) ActionAnswer
}

// The requests: the answer of GET /api/router (the settings without a secret, the leases, the
// log, uptime and memory), a change of one area (with the password check), and the confirmation
// that the page still reaches the router after a change that could cut it.
const (
	RouterShow = iota
	RouterApply
	RouterConfirm
)

// RouterRequest is one request as the daemon gets it; Area, Fields and Confirm go with
// RouterApply.
type RouterRequest struct {
	Kind    int
	Session uint64
	Area    string
	Fields  []Field
	Confirm Confirm
}

const areaField = "area"

func (s *Server) router(x *exchange) Router {
	if s.cfg.Router == nil {
		refuse(x.w, &x.req, &errNotFound, false, 0)
	}
	return s.cfg.Router
}

func routerPlain(kind int) func(s *Server, x exchange) bool {
	return func(s *Server, x exchange) bool {
		if r := s.router(&x); r != nil {
			ans := r.Do(RouterRequest{Kind: kind, Session: sessionKey(x.req.token)})
			writeAction(x.w, &x.req, &ans)
		}
		return false
	}
}

// routerApply reads the form (area, password, the area's fields), keeps the password to itself
// and hands the daemon the fields and the password check.
func (s *Server) routerApply(x exchange) bool {
	r := s.router(&x)
	if r == nil {
		return false
	}
	form, ok := parseForm(x.req.body, append([]string{passwordField, areaField}, r.Fields()...))
	clear(x.req.body)
	defer clearForm(form)
	peer, err := netip.ParseAddrPort(x.c.RemoteAddr().String())
	req := RouterRequest{Kind: RouterApply, Session: sessionKey(x.req.token)}
	var pw []byte
	for _, f := range form {
		switch f.name {
		case passwordField:
			pw = f.value
		case areaField:
			req.Area = string(f.value)
		default:
			req.Fields = append(req.Fields, Field{Name: f.name, Value: string(f.value)})
		}
	}
	if !x.req.form || !ok || err != nil || len(pw) == 0 || req.Area == "" {
		refuse(x.w, &x.req, &errBadReq, false, 0)
		return false
	}
	req.Confirm = func() LoginAnswer { return s.cfg.Auth.Confirm(peer.Addr(), x.req.token, pw) }
	ans := r.Do(req)
	writeAction(x.w, &x.req, &ans)
	return false
}
