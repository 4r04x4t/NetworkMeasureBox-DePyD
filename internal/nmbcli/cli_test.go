//go:build !router

package nmbcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	nmbclock "nmb/internal/clock"
	"os"
	"strings"
	"sync"
	"testing"
)

const testPW = "s3cret-pass"

// fakeBox is the web API: login, the read addresses, logout; it records what it was asked.
type fakeBox struct {
	mu         sync.Mutex
	asked      []string
	loggedOut  bool
	mustChange bool
	answers    map[string]string // more answers by path
}

func (b *fakeBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, r.Method+" "+r.URL.String())
	switch {
	case r.URL.Path == "/api/auth/login":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["username"] != "admin" || in["password"] != testPW {
			http.Error(w, `{"error":"login"}`, http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, sessionCookie("sid1"))
		_, _ = fmt.Fprintf(w, `{"csrf":"tok","must_change_password":%v}`, b.mustChange)
	case r.URL.Path == "/api/auth/logout":
		b.loggedOut = r.Header.Get(csrfHeader) == "tok"
	default:
		if c, err := r.Cookie(cookieName); err != nil || c.Value != "sid1" {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		if a, ok := b.answers[r.URL.Path]; ok {
			_, _ = io.WriteString(w, a)
			return
		}
		_, _ = io.WriteString(w, map[string]string{"/api/config": `{"speedtest_interval":30,"web_port":8080}`,
			"/api/status": `{"daemon":"ok"}`, "/api/report/dossier": "# report\n"}[r.URL.Path])
	}
}

type run struct {
	code     int
	out, err string
	socket   []string
}

func runCLI(t *testing.T, root bool, stdin string, box http.Handler, args ...string) run {
	t.Helper()
	var out, errb bytes.Buffer
	var r run
	rec := func(s string) int { r.socket = append(r.socket, s); return 0 }
	d := Deps{Root: root, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Version: "v1",
		Socket: Socket{
			Status:  func(j bool, _, _ io.Writer) int { return rec(fmt.Sprint("status ", j)) },
			Results: func(o bool, _, _ io.Writer) int { return rec(fmt.Sprint("results ", o)) },
			Speed:   func(c bool, _, _ io.Writer) int { return rec(fmt.Sprint("speed ", c)) },
			Config:  func(op ConfigOp, a string, _, _ io.Writer) int { return rec(fmt.Sprint("config ", op, " ", a)) },
			Update:  func(apply bool, _, _ io.Writer) int { return rec(fmt.Sprint("update ", apply)) },
		}}
	if box != nil {
		srv := httptest.NewServer(box)
		t.Cleanup(srv.Close)
		d.Web = Web{Base: srv.URL, Client: srv.Client(), Clock: nmbclock.New(nil, nil)}
	}
	r.code = Main(d, args)
	r.out, r.err = out.String(), errb.String()
	return r
}

// Root's commands go to nmbd's own clients with the right switches.
func TestRootUsesTheSocket(t *testing.T) {
	cases := map[string]string{
		"status --json": "status true", "status": "status false", "speed run": "speed false",
		"speed cancel": "speed true", "speed results": "results false", "outages": "results true",
		"config list": "config 0 ", "config list speed": "config 0 speed", "config get web_port": "config 1 web_port",
		"config set web_port=81": "config 2 web_port=81",
	}
	for line, want := range cases {
		r := runCLI(t, true, "", nil, strings.Fields(line)...)
		if r.code != 0 || len(r.socket) != 1 || r.socket[0] != want {
			t.Errorf("%s: %d %v (want %s)", line, r.code, r.socket, want)
		}
	}
}

// A change is root's only: never sent anywhere for another user.
func TestChangesRefusedWithoutRoot(t *testing.T) {
	box := &fakeBox{}
	for _, line := range []string{"speed run", "speed cancel", "config set web_port=81", "--web speed run"} {
		r := runCLI(t, false, testPW+"\n", box, strings.Fields(line)...)
		if r.code != ExitFailure || !strings.Contains(r.err, "root only") || len(r.socket) != 0 {
			t.Errorf("%s: %d %q %v", line, r.code, r.err, r.socket)
		}
	}
	if len(box.asked) != 0 {
		t.Fatalf("the web API was asked: %v", box.asked)
	}
}

// Reads without root: login, one fixed address, logout; config get prints its one member.
func TestWebReads(t *testing.T) {
	box := &fakeBox{}
	r := runCLI(t, false, testPW+"\n", box, "config", "get", "web_port")
	if r.code != 0 || strings.TrimSpace(r.out) != `{"web_port":8080}` || !box.loggedOut {
		t.Fatalf("%d %q %q %v", r.code, r.out, r.err, box.asked)
	}
	if strings.Join(box.asked, "|") != "POST /api/auth/login|GET /api/config|POST /api/auth/logout" {
		t.Fatalf("%v", box.asked)
	}
	if r := runCLI(t, true, testPW, box, "--web", "status"); r.code != 0 || strings.TrimSpace(r.out) != `{"daemon":"ok"}` || len(r.socket) != 0 {
		t.Fatalf("root --web: %+v", r)
	}
	if r := runCLI(t, true, testPW, box, "report"); r.code != 0 || r.out != "# report\n" {
		t.Fatalf("report: %+v", r)
	}
	if strings.Contains(strings.Join(box.asked, " "), testPW) {
		t.Fatal("the password is in an address")
	}
}

// Refusals: wrong password, a terminal, an empty or long password, a key that is no name, an
// unknown key, a password that must change first, a bad answer, usage errors.
func TestWebRefusals(t *testing.T) {
	box := &fakeBox{}
	cases := []struct {
		stdin string
		args  string
		code  int
		want  string
	}{
		{"wrong\n", "status", 1, "login refused"},
		{"", "status", 1, "standard input"},
		{strings.Repeat("x", 129), "status", 1, "longer than 128"},
		{testPW, "config get Bad/Key", 2, "bad key name"},
		{testPW, "config get nope", 1, "unknown_key"},
		{testPW, "speed results", 1, "bad_answer"},
		{testPW, "frobnicate", 2, "unknown command"},
		{testPW, "status --bogus", 2, "unknown option"},
		{testPW, "speed run --json", 2, "--json is not taken"},
		{testPW, "config get", 2, "wrong number"},
	}
	for _, c := range cases {
		r := runCLI(t, false, c.stdin, box, strings.Fields(c.args)...)
		if r.code != c.code || !strings.Contains(r.err, c.want) || strings.Contains(r.err, testPW) {
			t.Errorf("%q %q: %d %q", c.stdin, c.args, r.code, r.err)
		}
	}
	var out, errb bytes.Buffer
	d := Deps{Stdin: strings.NewReader(testPW), StdinTerminal: true, Stdout: &out, Stderr: &errb}
	if Main(d, []string{"status"}) != 1 || !strings.Contains(errb.String(), "never a terminal") {
		t.Fatalf("terminal: %q", errb.String())
	}
	box.mustChange = true
	if r := runCLI(t, false, testPW, box, "status"); r.code != 1 || !strings.Contains(r.err, "must be changed") || !box.loggedOut {
		t.Fatalf("must change: %+v", r)
	}
}

func TestHelpAndVersion(t *testing.T) {
	if r := runCLI(t, false, "", nil, "--help"); r.code != 0 || r.out != usage() {
		t.Fatalf("%+v", r)
	}
	if r := runCLI(t, false, "", nil, "version"); r.code != 0 || r.out != "nmb-cli v1\n" {
		t.Fatalf("%+v", r)
	}
	if r := runCLI(t, false, "", nil); r.code != 2 {
		t.Fatalf("%+v", r)
	}
}

// Every command of the table is in the usage text.
func TestUsageListsEveryCommand(t *testing.T) {
	for _, c := range commands() {
		if !strings.Contains(usage(), "  "+c.name) {
			t.Errorf("%s is not in the usage", c.name)
		}
	}
}

// The status answer is shown as it came, without colour codes in JSON.
func TestShowKeepsJSON(t *testing.T) {
	var out bytes.Buffer
	if showOne(Deps{Stdout: &out, Stderr: io.Discard}, call{name: "outages"}, [][]byte{[]byte(`{"rows":[]}`)}) != 0 || out.String() != "{\"rows\":[]}\n" {
		t.Fatal(out.String())
	}
}

// docs/cli/nmb-cli.md holds the usage text exactly.
func TestHelpMatchesReference(t *testing.T) {
	doc, err := os.ReadFile("../../docs/cli/nmb-cli.md")
	if err != nil {
		t.Fatal(err)
	}
	begin, end := "<!-- nmb-cli-help-begin -->\n```text\n", "```\n<!-- nmb-cli-help-end -->"
	text := string(doc)
	i, j := strings.Index(text, begin), strings.Index(text, end)
	if i < 0 || j < i || text[i+len(begin):j] != usage() {
		t.Fatal("docs/cli/nmb-cli.md differs from --help")
	}
	for _, l := range strings.Split(usage(), "\n") {
		if len(l) > 79 {
			t.Errorf("long usage line %q", l)
		}
	}
}
