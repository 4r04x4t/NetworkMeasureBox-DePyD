//go:build !router

package nmbcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/donate"
)

// Package CLI-2: latest, show, logs, run, update, donate, api, menu.

const (
	speedRows = `{"results":[` +
		`{"id":3,"ts":1764900000000,"engine":"cloudflare","down_bps":250000000,"up_bps":40000000,"ping_us":12300,"server_name":"VIE\u001b[31m"},` +
		`{"id":2,"ts":1764800000000,"engine":"ookla","down_bps":100000000,"up_bps":null,"ping_us":9000,"server_name":"X"},` +
		`{"id":1,"ts":1764700000000,"engine":"cloudflare","down_bps":1,"up_bps":1,"ping_us":1,"server_name":"old"}]}`
	logRows = `{"lines":[` +
		`{"service":"nmbd","record":{"time":"2026-12-05T10:00:00.123Z","level":"info","msg":"a"}},` +
		`{"service":"bot","record":{"time":"2026-12-05T10:00:01.000Z","level":"warn","msg":"b\u001b]0;x"}},` +
		`{"service":"nmbd","record":{"time":"2026-12-05T10:00:02.000Z","level":"error","msg":"c"}}],` +
		`"unavailable":["wg"]}`
)

func cli2Box() *fakeBox {
	return &fakeBox{answers: map[string]string{
		"/api/speed/results": speedRows, "/api/dev/logs": logRows, "/api/update": `{"state":"idle","available":false}`,
		"/api/events": `{"events":[]}`, "/api/box/info": `{"model":"pc"}`,
	}}
}

// latest asks the ok rows once and keeps each engine's newest; an engine without a row is null.
func TestLatest(t *testing.T) {
	box := cli2Box()
	r := runCLI(t, false, testPW, box, "latest", "--json")
	var got map[string]json.RawMessage
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(string(got["cloudflare"]), `"id":3`) || string(got["rtr"]) != "null" || len(got) != len(engines()) {
		t.Fatalf("%s", r.out)
	}
	if box.asked[1] != "GET /api/speed/results?limit=200&status=ok" {
		t.Fatalf("%v", box.asked)
	}
	r = runCLI(t, false, testPW, cli2Box(), "latest", "ookla")
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if r.code != 0 || len(lines) != 2 || !strings.Contains(lines[1], "100.0") || !strings.Contains(lines[1], "--") ||
		!strings.Contains(lines[1], "9.0") {
		t.Fatalf("%q", r.out)
	}
	r = runCLI(t, false, testPW, cli2Box(), "latest")
	if strings.ContainsRune(r.out, 0x1b) || !strings.Contains(r.out, "rtr         no result yet") {
		t.Fatalf("escape or missing row: %q", r.out)
	}
}

func TestLatestTimeIsLocal(t *testing.T) {
	want := time.UnixMilli(1764800000000).Format(timeLayout)
	r := runCLI(t, false, testPW, cli2Box(), "latest", "ookla")
	if !strings.Contains(r.out, want) {
		t.Fatalf("%q lacks %q", r.out, want)
	}
}

// logs sends the checked filters as a query and prints the newest -n lines, oldest first.
func TestLogs(t *testing.T) {
	box := cli2Box()
	r := runCLI(t, false, testPW, box, "logs", "nmbd", "-n", "2", "--level=warning", "--grep", "a b")
	if r.code != 0 || box.asked[1] != "GET /api/dev/logs?component=nmbd&level=warn&q=a+b" {
		t.Fatalf("%+v %v", r, box.asked)
	}
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if len(lines) != 2 || lines[0] != "2026-12-05 10:00:01  WARN  bot  b ]0;x" || !strings.HasPrefix(lines[1], "2026-12-05 10:00:02  ERROR") {
		t.Fatalf("%q", r.out)
	}
	if !strings.Contains(r.err, "no answer from: wg") {
		t.Fatalf("%q", r.err)
	}
	r = runCLI(t, false, testPW, cli2Box(), "logs", "--json", "-n", "1")
	var page struct {
		Lines       []json.RawMessage
		Unavailable []string
	}
	if r.code != 0 || json.Unmarshal([]byte(r.out), &page) != nil || len(page.Lines) != 1 || page.Unavailable[0] != "wg" {
		t.Fatalf("%q", r.out)
	}
}

// show prints {address: answer} of a fixed screen; api reads one allow-listed address.
func TestShowAndAPI(t *testing.T) {
	r := runCLI(t, false, testPW, cli2Box(), "show", "events")
	if r.code != 0 || strings.TrimSpace(r.out) != `{"/api/events":{"events":[]}}` {
		t.Fatalf("%+v", r)
	}
	box := cli2Box()
	r = runCLI(t, false, testPW, box, "api", "/api/box/info")
	if r.code != 0 || strings.TrimSpace(r.out) != `{"model":"pc"}` || box.asked[1] != "GET /api/box/info" {
		t.Fatalf("%+v %v", r, box.asked)
	}
}

// Refusals of the new commands: nothing is sent for any of them.
func TestCLI2Refusals(t *testing.T) {
	box := cli2Box()
	for _, line := range []string{
		"api /api/auth/logout", "api /api/status?x=1", "api http://evil/api/status", "api /api/../api/status",
		"api POST /api/status", "api /api/backup/export", "api /api/telegram", "show nope", "latest speedof",
		"logs ../x", "logs -n 0", "logs -n 10001", "logs --level loud", "logs --grep", "status --yes",
		"latest --level info", "run nope", "run speed.run x=1", "run update.apply", "run config.set nokv",
		"update --apply", "update --yes", "update --apply --yes --json", "menu x", "donate -n 3",
	} {
		r := runCLI(t, false, testPW, box, strings.Fields(line)...)
		if r.code != ExitUsage {
			t.Errorf("%s: %d %q", line, r.code, r.err)
		}
	}
	if len(box.asked) != 0 {
		t.Fatalf("sent: %v", box.asked)
	}
	r := runCLI(t, false, testPW, box, "logs", "--grep", "a\x1bb")
	if r.code != ExitUsage {
		t.Fatalf("control character taken: %+v", r)
	}
}

// run and update --apply are root's only; as root they are nmbd's own client bodies.
func TestRunAndUpdate(t *testing.T) {
	box := cli2Box()
	for _, line := range []string{"run speed.run", "run update.apply --yes", "update --apply --yes", "run config.set a=b"} {
		if r := runCLI(t, false, testPW, box, strings.Fields(line)...); r.code != ExitFailure || !strings.Contains(r.err, "root only") {
			t.Errorf("%s: %+v", line, r)
		}
	}
	if len(box.asked) != 0 {
		t.Fatalf("sent: %v", box.asked)
	}
	cases := map[string]string{
		"run speed.run": "speed false", "run speed.cancel": "speed true", "run update.check": "update false",
		"run update.apply --yes": "update true", "update": "update false", "update --apply --yes": "update true",
		"run config.set web_port=81": "config 2 web_port=81",
	}
	for line, want := range cases {
		r := runCLI(t, true, "", nil, strings.Fields(line)...)
		if r.code != 0 || len(r.socket) != 1 || r.socket[0] != want {
			t.Errorf("%s: %+v (want %s)", line, r, want)
		}
	}
	r := runCLI(t, false, testPW, box, "update", "--json")
	if r.code != 0 || !strings.Contains(r.out, `"available":false`) {
		t.Fatalf("web update: %+v", r)
	}
}

// donate prints internal/donate's list (the checked addresses), as text or JSON.
func TestDonate(t *testing.T) {
	r := runCLI(t, false, "", nil, "donate")
	if r.code != 0 || !strings.HasPrefix(r.out, "Support the project") || !strings.Contains(r.out, donate.PlainText("  ")) {
		t.Fatalf("%q", r.out)
	}
	r = runCLI(t, false, "", nil, "donate", "--json")
	var got []map[string]string
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || len(got) != len(donate.Addresses()) ||
		got[0]["address"] != donate.Addresses()[0].Address {
		t.Fatalf("%q", r.out)
	}
}

// Root's config with --json reads the web API (the settings area prints text).
func TestRootConfigJSONReadsWeb(t *testing.T) {
	box := cli2Box()
	r := runCLI(t, true, testPW, box, "config", "get", "web_port", "--json")
	if r.code != 0 || len(r.socket) != 0 || strings.TrimSpace(r.out) != `{"web_port":8080}` {
		t.Fatalf("%+v", r)
	}
}

func menuDeps(root bool, in string, secret func(string) (string, error)) (Deps, *bytes.Buffer, *bytes.Buffer, *[]string) {
	var out, errb bytes.Buffer
	var calls []string
	rec := func(s string) int { calls = append(calls, s); return 0 }
	return Deps{Root: root, Stdin: strings.NewReader(in), StdinTerminal: true, Stdout: &out, Stderr: &errb,
		Version: "v1", ReadSecret: secret,
		Socket: Socket{Status: func(bool, io.Writer, io.Writer) int { return rec("status") },
			Speed:   func(c bool, _, _ io.Writer) int { return rec("speed") },
			Results: func(bool, io.Writer, io.Writer) int { return rec("results") },
			Config:  func(ConfigOp, string, io.Writer, io.Writer) int { return rec("config") },
			Update:  func(bool, io.Writer, io.Writer) int { return rec("update") }}}, &out, &errb, &calls
}

// The menu runs the chosen commands through the same code and stops at 0 or the end of input.
func TestMenu(t *testing.T) {
	d, out, _, calls := menuDeps(true, "1\nx\n99\n8\n0\n", nil)
	if Main(d, []string{"menu"}) != 0 || strings.Join(*calls, ",") != "status,speed" {
		t.Fatalf("%v %q", *calls, out.String())
	}
	if !strings.Contains(out.String(), `No entry "x"`) || !strings.Contains(out.String(), `No entry "99"`) {
		t.Fatalf("%q", out.String())
	}
	d, out, _, _ = menuDeps(false, "", nil)
	if Main(d, []string{"menu"}) != 0 || strings.Contains(out.String(), "speed run") {
		t.Fatalf("a root entry for a user: %q", out.String())
	}
}

// A web read in the menu asks the password once without echo; without that way it is refused.
func TestMenuWebPassword(t *testing.T) {
	box := cli2Box()
	asked := 0
	d, out, errb, _ := menuDeps(false, "1\n1\n", func(string) (string, error) { asked++; return testPW, nil })
	d.Web = runCLIWeb(t, box)
	if Main(d, []string{"menu"}) != 0 || asked != 1 || strings.Count(out.String(), `{"daemon":"ok"}`) != 2 {
		t.Fatalf("%d %q %q", asked, out.String(), errb.String())
	}
	d, _, errb, _ = menuDeps(false, "1\n", nil)
	d.Web = runCLIWeb(t, box)
	if Main(d, []string{"menu"}) != 0 || !strings.Contains(errb.String(), "without echo") {
		t.Fatalf("%q", errb.String())
	}
}

// The menu needs a terminal; menu --json lists the entries for scripts.
func TestMenuNeedsTerminal(t *testing.T) {
	r := runCLI(t, false, "1\n", nil, "menu")
	if r.code != ExitUsage || !strings.Contains(r.err, "not a terminal") {
		t.Fatalf("%+v", r)
	}
	r = runCLI(t, false, "", nil, "menu", "--json")
	if r.code != 0 || !strings.HasPrefix(r.out, `[{"number":1,"command":"status"}`) {
		t.Fatalf("%+v", r)
	}
}

// Every menu entry is a command line the parser takes.
func TestMenuEntriesParse(t *testing.T) {
	for _, it := range menuItems() {
		if _, err := parse(it.args); err != nil {
			t.Errorf("%v: %v", it.args, err)
		}
	}
}

// Every read takes --json; no change does.
func TestJSONOnEveryRead(t *testing.T) {
	for _, c := range commands() {
		_, err := parse(append(strings.Fields(c.name), "--json"))
		if c.write && err == nil {
			t.Errorf("%s takes --json", c.name)
		}
		if !c.write && c.name != "help" && err != nil && !strings.Contains(err.Error(), "wrong number") &&
			!strings.Contains(err.Error(), "goes with") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// The parser takes any words without a panic and never accepts an unknown option.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"status --json", "logs nmbd -n 5 --level=warn --grep x", "run config.set a=b",
		"api /api/status", "update --apply --yes", "--web latest ookla", "logs -n", "menu"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		args := strings.Split(line, " ")
		c, err := parse(args)
		if err != nil {
			return
		}
		if c.name == "api" && !apiAllowed(c.arg) || c.opt.lines < 1 || c.opt.lines > maxLines {
			t.Fatalf("%q: %+v", line, c)
		}
		if c.write && c.json {
			t.Fatalf("%q: a change with --json", line)
		}
		if strings.ContainsAny(c.opt.grep, "\x00\n\r\x1b") {
			t.Fatalf("%q: control character in --grep", line)
		}
	})
}

func runCLIWeb(t *testing.T, box http.Handler) Web {
	t.Helper()
	srv := httptest.NewServer(box)
	t.Cleanup(srv.Close)
	return Web{Base: srv.URL, Client: srv.Client(), Clock: nmbclock.New(nil, nil)}
}

// The bash completion offers the tables' words (commands, engines, screens, actions, addresses).
func TestCompletionMatchesTables(t *testing.T) {
	b, err := os.ReadFile("../../packaging/completion/nmb-cli.bash")
	if err != nil {
		t.Fatal(err)
	}
	words := strings.Fields(strings.NewReplacer(`"`, " ", ";", " ").Replace(string(b)))
	want := append(append(append(engines(), screenNames()...), actionIDs()...), "/api/dev/log-levels", "/api/config/keys")
	for _, c := range commands() {
		want = append(want, strings.Fields(c.name)...)
	}
	for _, paths := range screens() {
		want = append(want, paths...)
	}
	for _, w := range want {
		if !slices.Contains(words, w) {
			t.Errorf("%s is not in the completion", w)
		}
	}
}

// SETUPCOL: latest shows the mode and uplink of each result, "--" for a part not known.
func TestLatestShowsModeAndUplink(t *testing.T) {
	body := []byte(`{"results":[{"engine":"iperf3","ts":1,"box_mode":"mode_a","uplink_kind":"ethernet"},{"engine":"ookla","ts":1}]}`)
	rows, ok := newestPerEngine(body)
	if !ok {
		t.Fatal("not read")
	}
	var b strings.Builder
	printLatest(&b, []string{"iperf3", "ookla"}, rows)
	if !strings.Contains(b.String(), "mode_a/ethernet") || !strings.Contains(b.String(), "--/--") {
		t.Errorf("%s", b.String())
	}
}
