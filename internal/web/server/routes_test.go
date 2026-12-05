//go:build !router

package server_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

func noop(*server.Request) server.Answer { return server.Answer{} }

// badRows are changes to a valid row, each of which must be refused.
func badRows() map[string]func(*server.Route) {
	return map[string]func(*server.Route){
		"same id":              func(r *server.Route) { r.Pattern = "/api/test/other" },
		"same address":         func(r *server.Route) { r.ID = "test.other" },
		"same address, {name}": func(r *server.Route) { r.ID, r.Pattern = "test.b", "/api/test/{x}" },
		"built-in id":          func(r *server.Route) { r.ID, r.Pattern = "health", "/api/test/h" },
		"built-in address":     func(r *server.Route) { r.ID, r.Pattern = "test.h", "/api/health" },
		"PUT":                  func(r *server.Route) { r.ID, r.Pattern, r.Method = "test.put", "/api/test/put", "PUT" },
		"no handler":           func(r *server.Route) { r.ID, r.Pattern, r.Handler = "test.nil", "/api/test/nil", nil },
		"a page address":       func(r *server.Route) { r.ID, r.Pattern = "test.page", "/speed" },
		"unclean address":      func(r *server.Route) { r.ID, r.Pattern = "test.dots", "/api/../x" },
		"role M":               func(r *server.Route) { r.ID, r.Pattern, r.Role = "test.m", "/api/test/m", "M" },
		"no role":              func(r *server.Route) { r.ID, r.Pattern, r.Role = "test.none", "/api/test/none", "" },
		"rate h":               func(r *server.Route) { r.ID, r.Pattern, r.Rate = "test.rate", "/api/test/rate", "h" },
		"open POST": func(r *server.Route) {
			r.ID, r.Pattern, r.Method, r.Role = "test.open", "/api/test/open", "POST", server.RoleAnyone
		},
		"public POST": func(r *server.Route) {
			r.ID, r.Pattern, r.Method, r.Role = "test.pub", "/api/test/pub", "POST", server.RolePublic
		},
	}
}

// REQ-RM-1248: one route list, one handler per id; a row that would weaken the table is
// refused, and the table is frozen once the server serves.
func TestRouteTableUnique(t *testing.T) {
	b := newBed(t, nil)
	seenID, seenAddr := map[string]bool{}, map[string]bool{}
	for _, rt := range b.srv.Routes() {
		if seenID[rt.ID] || seenAddr[rt.Method+" "+rt.Pattern] {
			t.Fatalf("twice in the table: %+v", rt)
		}
		seenID[rt.ID], seenAddr[rt.Method+" "+rt.Pattern] = true, true
	}
	want(t, "the server serves", b.get("/api/health"), 200, "")
	ok := server.Route{ID: "test.late", Method: "GET", Pattern: "/api/test/late", Role: server.RoleOwner, Rate: server.RateRead, Handler: noop}
	if err := b.srv.Register(ok); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("registered while serving: %v", err)
	}
	fresh, err := server.New(server.Config{Clock: b.clk, UI: loadUI(t), Auth: b.login, Health: func() string { return "ok" },
		Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Register(ok); err != nil {
		t.Fatal(err)
	}
	if err := fresh.Register(server.Route{ID: "test.a", Method: "GET", Pattern: "/api/test/{id}", Role: server.RoleOwner, Rate: server.RateRead, Handler: noop}); err != nil {
		t.Fatal(err)
	}
	for name, change := range badRows() {
		rt := ok
		change(&rt)
		if err := fresh.Register(rt); err == nil {
			t.Errorf("%s: registered", name)
		}
	}
}

type specFile struct {
	Routes []struct {
		ID, Method, Path, Role, Rate string
	} `json:"routes"`
	NotBuilt map[string]string `json:"not_built_in_this_step"`
	Also     struct {
		Routes []struct {
			ID, Method, Path, Role, Rate string
		} `json:"routes"`
	} `json:"also_built"`
}

// REQ-RM-1248 (brief D5): the table's own rows are the rows of F-04e 4.17's transport group;
// every row of the group is either built with the same method, address, role and rate, or
// named as not built in this step. Nothing is in the table that the contract does not have.
func TestRoutesMatchSpec(t *testing.T) {
	raw, err := os.ReadFile("testdata/routes_transport.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec specFile
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	b := newBed(t, nil)
	built := map[string]server.RouteInfo{}
	for _, rt := range b.srv.Routes() {
		built[rt.ID] = rt
	}
	for _, row := range spec.Routes {
		rt, ok := built[row.ID]
		_, later := spec.NotBuilt[row.ID]
		switch {
		case ok == later:
			t.Errorf("%s: built %v, named as not built %v", row.ID, ok, later)
		case ok && (rt.Method != row.Method || rt.Pattern != row.Path || string(rt.Role) != row.Role || rt.Rate != row.Rate):
			t.Errorf("%s: table %+v, contract %+v", row.ID, rt, row)
		}
		delete(built, row.ID)
	}
	alsoBuilt(t, spec, built)
	for id := range built {
		t.Errorf("%s is in the table and not in the contract", id)
	}
}

// alsoBuilt checks the rows of other groups built here (S-01h: sys.credentials and its alias)
// and takes them out of built.
func alsoBuilt(t *testing.T, spec specFile, built map[string]server.RouteInfo) {
	t.Helper()
	for _, row := range spec.Also.Routes {
		rt, ok := built[row.ID]
		if !ok || rt.Method != row.Method || rt.Pattern != row.Path || string(rt.Role) != row.Role || rt.Rate != row.Rate {
			t.Errorf("%s: table %+v, contract %+v", row.ID, rt, row)
		}
		delete(built, row.ID)
	}
}

func roleBed(t *testing.T, edit func(*server.Config)) (*bed, *echo) {
	t.Helper()
	e := &echo{}
	return newBed(t, edit,
		e.route("test.owner", "GET", "/api/test/owner", server.RoleOwner, server.RateRead),
		e.route("test.setlang", "POST", "/api/test/lang", server.RoleOwner, server.RateAction),
		e.route("test.results", "GET", "/api/test/results", server.RolePublic, server.RatePublic),
		e.route("test.setup", "GET", "/api/test/setup", server.RoleFirstStart, server.RateRead),
		e.route("test.setup.set", "POST", "/api/test/setup", server.RoleFirstStart, server.RateAction),
		e.route("test.item", "GET", "/api/test/items/{id}", server.RoleOwner, server.RateRead),
	), e
}

// withoutSession judges a route's answer to a request without a session ("" when right).
func withoutSession(t *testing.T, rt server.RouteInfo, a answer) string {
	t.Helper()
	open := rt.Role == server.RoleAnyone
	switch {
	case rt.Method == "POST" && rt.ID != "auth.login" && rt.Role != server.RoleOwner && rt.Role != server.RoleFirstStart:
		return "a POST that needs no session"
	case !open && a.status != 401:
		return "status " + strconv.Itoa(a.status) + ", want 401"
	case !open && a.errorOf(t).Code != server.CodeUnauthenticated:
		return "code " + a.errorOf(t).Code
	case open && (a.status == 401 || a.status == 403):
		return "an open route answered " + strconv.Itoa(a.status)
	}
	return ""
}

func target(pattern string) string {
	return strings.NewReplacer("{id}", "7", "{file}", "nothing.js").Replace(pattern)
}

// REQ-RM-1070, REQ-CL-0399, KF-0213: the whole table is walked. Without a session every route
// that is not open answers 401 and its handler does not run; every POST but the login needs a
// session (Python let the language be changed without one).
func TestEveryRouteRole(t *testing.T) {
	b, e := roleBed(t, nil)
	for _, rt := range b.srv.Routes() {
		if why := withoutSession(t, rt, b.do(req{method: rt.Method, target: target(rt.Pattern)})); why != "" {
			t.Errorf("%s (%s): %s", rt.ID, rt.Role, why)
		}
	}
	if e.runs.Load() != 0 {
		t.Fatalf("%d handlers ran without a session", e.runs.Load())
	}
	s := b.signIn()
	for _, rt := range b.srv.Routes() {
		if rt.ID == "auth.login" || rt.ID == "auth.logout" || strings.HasPrefix(rt.ID, "sys.credentials") {
			continue // the password change has tests of its own (credentials_test.go)
		}
		b.clk.Advance(time.Second)
		a := b.do(req{method: rt.Method, target: target(rt.Pattern), headers: s.headers()})
		// stream and jobs.get need a value the walk does not give: past the role, the input check
		inputFirst := (rt.ID == "stream" || rt.ID == "jobs.get") && a.status == 400
		if a.status != 200 && rt.ID != "asset" && !inputFirst {
			t.Errorf("%s with the session: %d %s", rt.ID, a.status, a.body)
		}
	}
	if e.runs.Load() != 6 {
		t.Fatalf("%d of the 6 registered handlers ran with the session", e.runs.Load())
	}
}

// REQ-CL-0092, REQ-RE-0303, REQ-TS-0125: public results are open only while switched on, only
// on a trusted network, and open nothing else.
func TestPublicResults(t *testing.T) {
	b, e := roleBed(t, func(c *server.Config) {
		c.Trust = trustOf
	})
	want(t, "off", b.get("/api/test/results"), 401, server.CodeUnauthenticated)
	b.public.Store(true)
	want(t, "on, trusted network", b.get("/api/test/results"), 200, "")
	if e.runs.Load() != 1 {
		t.Fatalf("runs %d", e.runs.Load())
	}
	want(t, "owner route stays closed", b.get("/api/test/owner"), 401, server.CodeUnauthenticated)
	want(t, "setup route stays closed", b.get("/api/test/setup"), 401, server.CodeUnauthenticated)
	want(t, "every POST stays closed", b.post("/api/test/lang", "{}"), 401, server.CodeUnauthenticated)
	want(t, "logout stays closed", b.post("/api/auth/logout", ""), 401, server.CodeUnauthenticated)
	b.publicRefused.Store(true)
	want(t, "on, but not a LAN client (WAN or VPN)", b.get("/api/test/results"), 401, server.CodeUnauthenticated)
	b.publicRefused.Store(false)
	far := b.do(req{target: "/api/test/results", local: untrusted, remote: farClient, host: "192.0.2.1"})
	want(t, "on, untrusted network", far, 403, server.CodeUntrustedNetwork)
	b.public.Store(false)
	want(t, "off again", b.get("/api/test/results"), 401, server.CodeUnauthenticated)
	if e.runs.Load() != 1 {
		t.Fatalf("runs %d", e.runs.Load())
	}
}

// F-04e 4.3.4: a request from a network that is not trusted gets nothing, the open routes
// included, even with a valid session; unknown counts as untrusted.
func TestUntrustedNetwork403(t *testing.T) {
	b, e := roleBed(t, func(c *server.Config) {
		c.Trust = trustOf
	})
	s := b.signIn()
	for _, local := range []string{untrusted, "192.0.2.2:80"} { // untrusted, and unknown to trustOf
		for _, rt := range b.srv.Routes() {
			a := b.do(req{method: rt.Method, target: target(rt.Pattern), local: local, remote: farClient,
				host: strings.TrimSuffix(local, ":80"), headers: s.headers()})
			if a.status != 403 {
				t.Fatalf("%s on %s: %d", rt.ID, local, a.status)
			}
			if strings.HasPrefix(rt.Pattern, "/api/") && a.errorOf(t).Code != server.CodeUntrustedNetwork {
				t.Fatalf("%s: code %s", rt.ID, a.errorOf(t).Code)
			}
		}
	}
	if a := b.do(req{target: "/", local: untrusted, remote: farClient, host: "192.0.2.1"}); !strings.Contains(string(a.body), `data-code="untrusted_network"`) {
		t.Fatalf("page on an untrusted network: %s", a.body)
	}
	if e.runs.Load() != 0 {
		t.Fatal("a handler ran for an untrusted network")
	}
	// the default trusts the loopback only
	d := newBed(t, nil)
	want(t, "default trust, not loopback", d.do(req{target: "/api/health", local: untrusted, remote: farClient, host: "192.0.2.1"}), 403, server.CodeUntrustedNetwork)
	want(t, "default trust, loopback", d.get("/api/health"), 200, "")
}

// F-04e 4.3.5: while the first start is open, the A and S routes answer on any network (S
// with a session); everything else stays refused there.
func TestFirstStartOpen(t *testing.T) {
	b, e := roleBed(t, nil)
	far := func(method, target string, headers ...string) answer {
		return b.do(req{method: method, target: target, local: untrusted, remote: farClient, host: "192.0.2.1", headers: headers})
	}
	want(t, "closed", far("GET", "/api/auth/session"), 403, server.CodeUntrustedNetwork)
	b.first.Store(true)
	a := far("GET", "/api/auth/session")
	if m := sessionState(t, a); m["first_start_open"] != true {
		t.Fatalf("session state: %v", m)
	}
	want(t, "S without a session", far("GET", "/api/test/setup"), 401, server.CodeUnauthenticated)
	b.clk.Advance(time.Second)
	login := b.do(req{method: "POST", target: "/api/auth/login", body: `{"username":"admin","password":"` + password + `"}`,
		local: untrusted, remote: farClient, host: "192.0.2.1"})
	want(t, "login during the first start", login, 200, "")
	var out struct{ CSRF string }
	_ = json.Unmarshal(login.body, &out)
	cookie, _, _ := strings.Cut(strings.TrimPrefix(login.header.Get("Set-Cookie"), "nmb_sid="), ";")
	s := session{cookie: cookie, csrf: out.CSRF}
	want(t, "S with the session", far("GET", "/api/test/setup", s.headers()...), 200, "")
	want(t, "S POST with the session", far("POST", "/api/test/setup", s.headers()...), 200, "")
	want(t, "O with the session", far("GET", "/api/test/owner", s.headers()...), 403, server.CodeUntrustedNetwork)
	want(t, "P", far("GET", "/api/test/results", s.headers()...), 403, server.CodeUntrustedNetwork)
	b.first.Store(false)
	want(t, "closed again", far("GET", "/api/test/setup", s.headers()...), 403, server.CodeUntrustedNetwork)
	if e.runs.Load() != 2 {
		t.Fatalf("runs %d, want 2", e.runs.Load())
	}
}

// A {name} segment reaches the handler as a path value.
func TestPathValues(t *testing.T) {
	b, _ := roleBed(t, nil)
	s := b.signIn()
	a := b.get("/api/test/items/speed-12", s.headers()...)
	want(t, "item", a, 200, "")
	if !strings.Contains(string(a.body), `"path":{"id":"speed-12"}`) || !strings.Contains(string(a.body), `"session":true`) {
		t.Fatalf("body %s", a.body)
	}
	want(t, "no segment", b.get("/api/test/items/", s.headers()...), 404, server.CodeNotFound)
	want(t, "two segments", b.get("/api/test/items/a/b", s.headers()...), 404, server.CodeNotFound)
}

// SMALLGAPS d: without a LAN rule (PublicPeer nil) the switch alone opens nothing.
func TestPublicResultsNeedPeerRule(t *testing.T) {
	b, e := roleBed(t, func(c *server.Config) { c.Trust, c.PublicPeer = trustOf, nil })
	b.public.Store(true)
	want(t, "on, no peer rule", b.get("/api/test/results"), 401, server.CodeUnauthenticated)
	if e.runs.Load() != 0 {
		t.Fatal("ran without the peer rule")
	}
}
