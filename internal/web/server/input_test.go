//go:build !router

package server_test

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"nmb/internal/web/server"
)

func typedFields() []server.Field {
	return []server.Field{
		{Name: "flag", Kind: server.KindBool},
		{Name: "count", Kind: server.KindInt, Required: true, Min: 1, Max: 10},
		{Name: "ratio", Kind: server.KindNum, FMin: 0, FMax: 1},
		{Name: "name", Kind: server.KindStr, Min: 1, Max: 8},
		{Name: "mode", Alias: "speed_mode", Kind: server.KindEnum, Enum: []string{"fast", "slow"}},
	}
}

// typedRoute is a made-up route with one member of every type; it answers what it was given.
func typedRoute(runs *atomic.Int64) server.Route {
	return server.Route{ID: "test.typed", Method: "POST", Pattern: "/api/test/typed", Role: server.RoleOwner,
		Rate: server.RateAction, Body: typedFields(),
		Handler: func(r *server.Request) server.Answer {
			runs.Add(1)
			out := map[string]any{"count": r.Body.Int("count")}
			if r.Body.Has("flag") {
				out["flag"] = r.Body.Bool("flag")
			}
			if r.Body.Has("ratio") {
				out["ratio"] = r.Body.Num("ratio")
			}
			if r.Body.Has("name") {
				out["name"] = r.Body.Str("name")
			}
			if r.Body.Has("mode") {
				out["mode"] = r.Body.Str("mode")
			}
			return server.Answer{Body: out}
		}}
}

type bodyCase struct {
	Name    string   `json:"name"`
	Body    string   `json:"body"`
	BodyHex string   `json:"body_hex"`
	Code    string   `json:"code"`
	Issues  []string `json:"issues"`
}

func bodyCases(t testing.TB) []bodyCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/body_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []bodyCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Cases) < 50 {
		t.Fatalf("vectors: %v, %d cases", err, len(file.Cases))
	}
	for i := range file.Cases {
		if file.Cases[i].BodyHex != "" {
			b, err := hex.DecodeString(file.Cases[i].BodyHex)
			if err != nil {
				t.Fatal(err)
			}
			file.Cases[i].Body = string(b)
		}
	}
	return file.Cases
}

func issueList(e server.Error) []string {
	var out []string
	for _, is := range e.Issues {
		out = append(out, is.Field+":"+is.Code)
	}
	return out
}

// REQ-RM-1062, REQ-CL-0401, REQ-CL-0443, REQ-RM-1173; KF-0062, KF-0489: the table of F-04e
// 4.6.2 through HTTP. An invalid body is 400 with its reason, never 500, and the handler does
// not run (Python ran with defaults).
func TestBodyRules(t *testing.T) {
	var runs atomic.Int64
	b := newBed(t, nil, typedRoute(&runs))
	s := b.signIn()
	for _, c := range bodyCases(t) {
		b.clk.Advance(time.Second)
		before := runs.Load()
		a := b.post("/api/test/typed", c.Body, s.headers()...)
		if c.Code == "" {
			if a.status != 200 || runs.Load() != before+1 {
				t.Errorf("%s: %d %s", c.Name, a.status, a.body)
			}
			continue
		}
		e := a.errorOf(t)
		if a.status != 400 || e.Code != c.Code || runs.Load() != before {
			t.Errorf("%s: status %d code %q (want 400 %q), ran %v", c.Name, a.status, e.Code, c.Code, runs.Load() != before)
		}
		if got := issueList(e); strings.Join(got, " ") != strings.Join(c.Issues, " ") {
			t.Errorf("%s: issues %v, want %v", c.Name, got, c.Issues)
		}
		for _, is := range e.Issues {
			if is.Key != "api.error."+is.Code {
				t.Errorf("%s: issue key %q", c.Name, is.Key)
			}
		}
	}
}

// F-04e 4.6.2 limits: 256 members, 1,024 items, at most 50 issues in one answer.
func TestBodyLimits(t *testing.T) {
	members := func(n int) string {
		var sb strings.Builder
		sb.WriteString(`{"count":3`)
		for i := range n - 1 {
			sb.WriteString(`,"m` + strconv.Itoa(i) + `":1`)
		}
		return sb.String() + "}"
	}
	_, e := server.ParseBody([]byte(members(256)), typedFields())
	if e == nil || e.Code != server.CodeUnknownField || len(e.Issues) != 50 {
		t.Fatalf("256 members: %+v", e)
	}
	if _, e = server.ParseBody([]byte(members(257)), typedFields()); e == nil || e.Code != server.CodeLength || len(e.Issues) != 0 {
		t.Fatalf("257 members: %+v", e)
	}
	items := func(n int) string { return `{"count":3,"x":[0` + strings.Repeat(",0", n-1) + `]}` }
	if _, e = server.ParseBody([]byte(items(1024)), typedFields()); e == nil || e.Code != server.CodeUnknownField {
		t.Fatalf("1024 items: %+v", e)
	}
	if _, e = server.ParseBody([]byte(items(1025)), typedFields()); e == nil || e.Code != server.CodeLength {
		t.Fatalf("1025 items: %+v", e)
	}
	long := `{"count":3,"` + strings.Repeat("é", 100) + `":1}`
	if _, e = server.ParseBody([]byte(long), typedFields()); e == nil || len(e.Issues[0].Field) != 64 || !utf8.ValidString(e.Issues[0].Field) {
		t.Fatalf("a long member name is not cut on a character: %+v", e)
	}
}

// KF-0383, KF-0385: no text switches and no silent clamping: the handler gets exactly what
// was sent, and a value that is not of its type or range is refused whole.
func TestStrictTypes(t *testing.T) {
	var runs atomic.Int64
	b := newBed(t, nil, typedRoute(&runs))
	s := b.signIn()
	a := b.post("/api/test/typed", `{"flag":false,"count":10,"ratio":1,"name":" a b ","mode":"slow"}`, s.headers()...)
	want(t, "valid", a, 200, "")
	if string(a.body) != `{"count":10,"flag":false,"mode":"slow","name":" a b ","ratio":1}` {
		t.Fatalf("the handler got %s", a.body)
	}
	refused := map[string]string{
		`{"count":10,"flag":"false"}`: "type", `{"count":10,"flag":"no"}`: "type", `{"count":10,"flag":"0"}`: "type",
		`{"count":"10"}`: "type", `{"count":11}`: "range", `{"count":10.5}`: "type", `{"count":10,"ratio":1.0000001}`: "range",
		`{"count":true}`: "type", `{"count":10,"mode":"SLOW"}`: "not_allowed", `{"count":[10]}`: "type",
	}
	for body, code := range refused {
		b.clk.Advance(time.Second)
		want(t, body, b.post("/api/test/typed", body, s.headers()...), 400, code)
	}
	if runs.Load() != 1 {
		t.Fatalf("the handler ran %d times", runs.Load())
	}
	b.clk.Advance(time.Second)
	e := b.post("/api/test/typed", `{"count":11}`, s.headers()...).errorOf(t)
	if e.Params["field"] != "count" || e.Params["min"] != float64(1) || e.Params["max"] != float64(10) || strings.Contains(e.Detail, "11") {
		t.Fatalf("range refusal: %+v", e)
	}
}

// KF-0215: a control character anywhere in a body is refused, member names included; the
// login's password is no exception.
func TestControlChars(t *testing.T) {
	for r := rune(0); r <= 0xa0; r++ {
		control := r < 0x20 || (r >= 0x7f && r <= 0x9f)
		quoted, _ := json.Marshal("a" + string(r) + "b")
		for _, body := range []string{`{"count":3,"name":` + string(quoted) + `}`, `{"count":3,` + string(quoted) + `:1}`, `{"count":3,"x":{"y":[` + string(quoted) + `]}}`} {
			_, e := server.ParseBody([]byte(body), typedFields())
			has := e != nil && strings.Contains(strings.Join(issueList(*e), " "), ":control_char")
			if has != control {
				t.Fatalf("U+%04X in %q: control_char reported %v, want %v", r, body, has, control)
			}
		}
	}
	b := newBed(t, nil)
	b.clk.Advance(time.Second)
	a := b.post("/api/auth/login", `{"username":"admin","password":"correct horse\u0000battery"}`)
	want(t, "control character in the password", a, 400, server.CodeControlChar)
	a = b.post("/api/auth/login", `{"username":"ad\u001bmin","password":"`+password+`"}`)
	want(t, "control character in the user name", a, 400, server.CodeControlChar)
	a = b.post("/api/auth/login", `{"username":"ad min","password":"`+password+`"}`)
	want(t, "a user name that is no user64", a, 400, server.CodePattern)
	if st := b.login.Stats(); st.OK+st.Failed != 0 {
		t.Fatalf("the login ran: %+v", st)
	}
}

func queryFields() []server.Field {
	return []server.Field{
		{Name: "on", Kind: server.KindBool},
		{Name: "limit", Kind: server.KindInt, Min: 1, Max: 500},
		{Name: "days", Kind: server.KindNum, FMin: 0.01, FMax: 3650},
		{Name: "raw", Kind: server.KindEnum, Enum: []string{"0", "1"}},
		{Name: "q", Kind: server.KindStr, Min: 0, Max: 16},
	}
}

// F-04e 4.6.1: the query grammar, with the document's own examples.
func TestQueryRules(t *testing.T) {
	good := map[string]func(server.Values) bool{
		"":                      func(v server.Values) bool { return !v.Has("on") },
		"on=false":              func(v server.Values) bool { return v.Has("on") && !v.Bool("on") },
		"on=true&limit=15":      func(v server.Values) bool { return v.Bool("on") && v.Int("limit") == 15 },
		"raw=1":                 func(v server.Values) bool { return v.Str("raw") == "1" },
		"days=0.5":              func(v server.Values) bool { return v.Num("days") == 0.5 },
		"days=30":               func(v server.Values) bool { return v.Num("days") == 30 },
		"q=a+b":                 func(v server.Values) bool { return v.Str("q") == "a+b" },
		"q=a%20b%2Bc":           func(v server.Values) bool { return v.Str("q") == "a b+c" },
		"q=%C3%A9":              func(v server.Values) bool { return v.Str("q") == "é" },
		"q=":                    func(v server.Values) bool { return v.Has("q") && v.Str("q") == "" },
		"_=1700000000&limit=1":  func(v server.Values) bool { return v.Int("limit") == 1 && !v.Has("_") },
		"%6Cimit=2":             func(v server.Values) bool { return v.Int("limit") == 2 },
		"q=%2525":               func(v server.Values) bool { return v.Str("q") == "%25" },
		"limit=500&days=3650.0": func(v server.Values) bool { return v.Int("limit") == 500 },
	}
	for raw, check := range good {
		v, e := server.ParseQuery(raw, queryFields(), false)
		if e != nil || !check(v) {
			t.Errorf("%q: %+v %+v", raw, v, e)
		}
	}
	bad := map[string]string{
		"on=1": "type", "on=True": "type", "on=yes": "type", "on=": "type", "limit=015": "type", "limit=1e2": "type",
		"limit=+5": "type", "limit=5.0": "type", "limit=-0": "type", "limit=12345678901234567": "type", "limit=0": "range",
		"limit=501": "range", "limit=-1": "range", "limit= 5": "type", "days=1e3": "type", "days=.5": "type", "days=5.": "type",
		"days=inf": "type", "days=NaN": "type", "days=+1": "type", "days=01": "type", "days=0.0000000001": "type",
		"days=0.001": "range", "days=4000": "range", "raw=2": "not_allowed", "raw=true": "not_allowed",
		"q=12345678901234567": "length", "q=a%00b": "control_char", "q=a%0Ab": "control_char",
		"limit=1&limit=1": "duplicate_param", "limit=1&%6Cimit=2": "duplicate_param", "other=1": "unknown_param",
		"lang=en": "unknown_param", "Limit=1": "unknown_param", "q=%zz": "invalid", "q=%ff": "invalid", "=1": "invalid",
		"limit=1&&on=true": "invalid", "limit=1&": "invalid", "on=1&limit=0": "invalid",
		"q=" + strings.Repeat("a", 5000): "length",
	}
	for raw, code := range bad {
		if _, e := server.ParseQuery(raw, queryFields(), false); e == nil || e.Code != code {
			t.Errorf("%.40q: %+v, want %s", raw, e, code)
		}
	}
	if v, e := server.ParseQuery("lang=de", queryFields(), true); e != nil || v.Str("lang") != "de" {
		t.Errorf("lang on a route that renders text: %+v %+v", v, e)
	}
}

func knownCodes() map[string]bool {
	out := map[string]bool{}
	for _, c := range []string{"invalid_json", "not_object", "duplicate_key", "unknown_field", "unknown_param", "duplicate_param",
		"missing_field", "type", "range", "length", "not_allowed", "pattern", "control_char", "invalid"} {
		out[c] = true
	}
	return out
}

// acceptedBody fails when an accepted body is not what the declarations allow.
func acceptedBody(t *testing.T, raw []byte, vals server.Values) {
	t.Helper()
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var doc map[string]json.RawMessage
	if !utf8.Valid(raw) || json.Unmarshal(raw, &doc) != nil || doc == nil {
		t.Fatalf("accepted %q", raw)
	}
	if n := vals.Int("count"); n < 1 || n > 10 || len(doc) > 5 {
		t.Fatalf("accepted %q with count %d and %d members", raw, n, len(doc))
	}
	if vals.Has("name") && (len(vals.Str("name")) < 1 || len(vals.Str("name")) > 8 || strings.ContainsAny(vals.Str("name"), "\x00\n\r\x1b\x7f")) {
		t.Fatalf("accepted name %q", vals.Str("name"))
	}
	if strings.Count(string(raw), `"count"`) > 1 && !strings.Contains(string(raw), `\"`) && !vals.Has("name") {
		t.Fatalf("accepted a member twice: %q", raw)
	}
}

// FuzzBody: the reader never panics, refuses with a 400 code only, and what it accepts is one
// JSON object in UTF-8 whose members are all declared, each once, of the declared type.
func FuzzBody(f *testing.F) {
	for _, c := range bodyCases(f) {
		f.Add([]byte(c.Body))
	}
	codes := knownCodes()
	f.Fuzz(func(t *testing.T, raw []byte) {
		vals, e := server.ParseBody(raw, typedFields())
		if e != nil {
			if !codes[e.Code] || server.StatusOf(e.Code) != 400 || len(e.Issues) > 50 || len(e.Detail) > 1024 {
				t.Fatalf("refusal %+v", e)
			}
			return
		}
		acceptedBody(t, raw, vals)
	})
}

// acceptedQuery fails when an accepted query is not what the declarations allow.
func acceptedQuery(t *testing.T, raw string, vals server.Values) {
	t.Helper()
	if len(raw) > 4096 || strings.Contains(raw, "&&") {
		t.Fatalf("accepted %q", raw)
	}
	if vals.Has("limit") && (vals.Int("limit") < 1 || vals.Int("limit") > 500) {
		t.Fatalf("accepted limit %d from %q", vals.Int("limit"), raw)
	}
	if vals.Has("q") && (len(vals.Str("q")) > 16 || !utf8.ValidString(vals.Str("q")) || strings.ContainsAny(vals.Str("q"), "\x00\n\r")) {
		t.Fatalf("accepted q %q", vals.Str("q"))
	}
	if vals.Has("raw") && vals.Str("raw") != "0" && vals.Str("raw") != "1" {
		t.Fatalf("accepted raw %q", vals.Str("raw"))
	}
}

// FuzzQuery: the same for the query grammar.
func FuzzQuery(f *testing.F) {
	for _, s := range []string{"", "on=true&limit=15", "q=a%20b%2Bc", "limit=015", "limit=1&limit=1", "q=%zz", "_=1", "days=0.5&raw=1", "lang=de"} {
		f.Add(s)
	}
	codes := knownCodes()
	f.Fuzz(func(t *testing.T, raw string) {
		vals, e := server.ParseQuery(raw, queryFields(), false)
		if e != nil {
			if !codes[e.Code] || len(e.Issues) > 50 {
				t.Fatalf("refusal %+v", e)
			}
			return
		}
		acceptedQuery(t, raw, vals)
	})
}

// FuzzHost: an allowed Host is, by a second and simpler reading, a name or address of the box.
func FuzzHost(f *testing.F) {
	for _, s := range []string{"localhost", "localhost:8080", "[::1]:80", "127.0.0.1", "box.test", "evil.example", "192.0.2.9:80",
		"[2001:db8::9]", "localhost.evil.example", "[::1", "localhost:", ":80", "LOCALHOST.", "127.1", "[2001:db8::9%25eth0]", "192.0.2.9."} {
		f.Add(s)
	}
	local := netip.MustParseAddr("192.0.2.1")
	names := []string{"box.test", "192.0.2.9", "2001:db8::9"}
	f.Fuzz(func(t *testing.T, header string) {
		if !server.HostAllowed(header, local, names) {
			return
		}
		host := header
		if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
			if _, err := strconv.ParseUint(host[i+1:], 10, 16); err != nil && len(host[i+1:]) != 5 {
				t.Fatalf("allowed %q with a port that is no number", header)
			}
			host = host[:i]
		}
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		if a, err := netip.ParseAddr(host); err == nil {
			a = a.Unmap()
			if !a.IsLoopback() && a != local && a.String() != "192.0.2.9" && a.String() != "2001:db8::9" {
				t.Fatalf("allowed the address %q", header)
			}
			return
		}
		if name := strings.TrimSuffix(strings.ToLower(host), "."); name != "localhost" && name != "box.test" {
			t.Fatalf("allowed the name %q", header)
		}
	})
}
