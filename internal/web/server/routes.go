//go:build !router

package server

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/web/lite"
)

// The route table (brief D5; REQ-RM-1248): one list of every address the server answers, with
// the role, the rate class and the declared input of each. The handlers of other areas are
// added with Register before Serve; afterwards the table is frozen. Nothing is answered that
// is not in the table: an unknown /api/ address is 404 as JSON, a known address with another
// method 405 with Allow, and no redirect is ever sent.
//
// The table is matched by this file, not by http.ServeMux: ServeMux answers a path without its
// trailing slash with a redirect and writes its own text bodies for 404 and 405, and F-04e 4.8
// wants the one error body on every refusal.

// Role is who may call a route (F-04e 4.3.1).
type Role string

const (
	RoleAnyone     Role = "A"
	RolePublic     Role = "P" // anyone on a trusted network while public results are on, else the owner
	RoleFirstStart Role = "S" // a session; also from an untrusted network while the first start is open
	RoleOwner      Role = "O"
)

const (
	apiPrefix      = "/api/"
	defaultMaxBody = 64 << 10
	allowRead      = "GET, HEAD"
)

// Request is what a handler gets: validated input only, nothing of the transport.
type Request struct {
	Ctx     context.Context
	RouteID string
	// Peer is the client's address; Session whether the request carries a live session.
	Peer    netip.Addr
	Session bool
	// Local is the box's own address the request arrived on (no zone); invalid when unknown.
	Local netip.Addr
	Query Values
	Body  Values
	// Path holds the values of the pattern's {name} segments.
	Path map[string]string

	// The session seams (confirm.go): never the token itself.
	confirm func(pw []byte) lite.LoginAnswer
	key     string
}

// Answer is a handler's result: Body as JSON with Status (200 when 0), or Err.
type Answer struct {
	Status int
	Body   any
	Err    *Error

	location string // set by JobStarted only
}

// Handler serves one route. It only parses and formats (REQ-RM-1247).
type Handler func(*Request) Answer

// Route is one row of the table.
type Route struct {
	ID      string
	Method  string // GET (also answers HEAD) or POST
	Pattern string // a path; a segment written {name} takes any one segment
	Role    Role
	Rate    string
	Query   []Field
	Body    []Field
	// Lang: the route renders text and takes ?lang.
	Lang bool
	// MaxBody is the body limit in bytes; 0 is 64 KiB.
	MaxBody int64
	Handler Handler
	// AllowMustChange: a session opened under the factory default may call it (brief S-01h
	// D4). Only this package's own login routes set it; Register refuses it, so a route of
	// another area is gated by default.
	AllowMustChange bool

	raw   func(s *Server, x *exchange) // a built-in route that writes its own answer
	pages bool                         // the page route: every address outside the reserved prefixes
}

// RouteInfo is a row as tests and the spec check read it.
type RouteInfo struct {
	ID, Method, Pattern string
	Role                Role
	Rate                string
}

// Routes lists the table.
func (s *Server) Routes() []RouteInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RouteInfo, 0, len(s.table))
	for _, rt := range s.table {
		out = append(out, RouteInfo{rt.ID, rt.Method, rt.Pattern, rt.Role, rt.Rate})
	}
	return out
}

// Register adds a route of another area. It refuses a row that would weaken the table: an id
// or an address used twice, a method other than GET and POST, a role or rate class this step
// does not build, an address outside /api/, and a POST that does not need a session (every
// state change needs the owner, REQ-CL-0399).
func (s *Server) Register(rt Route) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frozen {
		return errors.New("web: the route table is frozen once the server serves")
	}
	rt.raw, rt.pages = nil, false
	if rt.ID == "" || rt.Handler == nil {
		return errors.New("web: a route needs an id and a handler")
	}
	if rt.AllowMustChange {
		return errors.New("web: route " + rt.ID + ": only the login's routes are open to a session that must change its password")
	}
	if why := refusedRow(rt); why != "" {
		return errors.New("web: route " + rt.ID + ": " + why)
	}
	return s.add(rt)
}

// refusedRow is why a row of another area is not taken ("" when it is).
func refusedRow(rt Route) string {
	post := rt.Method == http.MethodPost
	needsSession := rt.Role == RoleOwner || rt.Role == RoleFirstStart
	if why := refusedShape(rt); why != "" {
		return why
	}
	switch {
	case post && !needsSession:
		return "a POST needs a session"
	case rt.MaxBody < 0 || (!post && len(rt.Body) > 0):
		return "body declared wrongly"
	case slices.ContainsFunc(rt.Query, func(f Field) bool { return f.Kind == KindStrList || f.Kind == KindText }):
		return "a list or a scalar text is a body member only"
	}
	return ""
}

// refusedShape is why a row's address, method, role or rate class is not taken ("" when it is).
func refusedShape(rt Route) string {
	switch {
	case !strings.HasPrefix(rt.Pattern, apiPrefix) || rt.Pattern != cleanPath(rt.Pattern):
		return "the address must be a clean path under /api/"
	case rt.Method != http.MethodGet && rt.Method != http.MethodPost:
		return "only GET and POST are routed"
	case !strings.Contains(string(RoleAnyone+RolePublic+RoleFirstStart+RoleOwner), string(rt.Role)) || len(rt.Role) != 1:
		return "role not built"
	case !strings.Contains(RateRead+RateAction+RatePublic, rt.Rate) || len(rt.Rate) != 1:
		return "rate class not built"
	}
	return ""
}

// add appends a checked row; an id or method and address used twice is refused. mu is held.
func (s *Server) add(rt Route) error {
	for i := range s.table {
		if s.table[i].ID == rt.ID {
			return errors.New("web: route id used twice: " + rt.ID)
		}
		if s.table[i].Method == rt.Method && samePattern(s.table[i].Pattern, rt.Pattern) {
			return errors.New("web: route address used twice: " + rt.ID)
		}
	}
	s.table = append(s.table, rt)
	return nil
}

// samePattern: two patterns that take the same addresses (the names of {segments} aside).
func samePattern(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if as[i] != bs[i] && !(isVar(as[i]) && isVar(bs[i])) {
			return false
		}
	}
	return true
}

func isVar(seg string) bool {
	return len(seg) > 2 && seg[0] == '{' && seg[len(seg)-1] == '}'
}

// matchPattern holds a path against a pattern; the {name} values when it fits.
func matchPattern(pattern, path string) (map[string]string, bool) {
	if !strings.Contains(pattern, "{") {
		return nil, pattern == path
	}
	ps, segs := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(segs) {
		return nil, false
	}
	vars := map[string]string{}
	for i := range ps {
		switch {
		case isVar(ps[i]) && segs[i] != "":
			vars[ps[i][1:len(ps[i])-1]] = segs[i]
		case ps[i] != segs[i]:
			return nil, false
		}
	}
	return vars, true
}

// found is the outcome of looking an address up.
type found struct {
	route *Route
	vars  map[string]string
	allow string // the path is known for these methods only (405)
}

// lookup finds the row of a method and path. HEAD is GET; a path that is not clean matches
// nothing; an address written out wins over one with a {name} segment.
func lookup(table []Route, method, path string) found {
	if method == http.MethodHead {
		method = http.MethodGet
	}
	if path != cleanPath(path) {
		return found{}
	}
	var f found
	for _, withVars := range []bool{false, true} {
		if hit := scan(table, method, path, withVars, &f); hit.route != nil {
			return hit
		}
	}
	if f.allow != "" || reserved(path) {
		return f
	}
	for i := range table {
		if table[i].pages && method == http.MethodGet {
			return found{route: &table[i]}
		}
		if table[i].pages {
			return found{allow: allowRead}
		}
	}
	return f
}

// scan looks through the rows with or without {name} segments; the methods of rows that fit
// the path but not the method are added to f.allow.
func scan(table []Route, method, path string, withVars bool, f *found) found {
	for i := range table {
		rt := &table[i]
		if rt.pages || strings.Contains(rt.Pattern, "{") != withVars {
			continue
		}
		vars, ok := matchPattern(rt.Pattern, path)
		switch {
		case !ok:
		case rt.Method == method:
			return found{route: rt, vars: vars}
		case f.allow == "":
			f.allow = allowOf(rt.Method)
		case !strings.Contains(f.allow, rt.Method):
			f.allow += ", " + allowOf(rt.Method)
		}
	}
	return found{}
}

func allowOf(method string) string {
	if method == http.MethodGet {
		return allowRead
	}
	return method
}

// reserved: the prefixes that are never a page (F-04e 4.1 rule 1).
func reserved(path string) bool {
	for _, p := range []string{apiPrefix, "/assets/", "/export/", "/download/", "/static/", "/i18n/"} {
		if strings.HasPrefix(path, p) || path == p[:len(p)-1] {
			return true
		}
	}
	return false
}

// cleanPath is the path when it is already in its one form (absolute, no empty, "." or ".."
// segment, no trailing slash but for "/"), else "".
func cleanPath(p string) string {
	if p == "/" {
		return p
	}
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return ""
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	return p
}
