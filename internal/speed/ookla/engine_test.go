//go:build !router

package ookla

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
)

const testVersion = "1.2.0"

// golden is a full result in the program's form (S-06 OUTPUT; reserved names and addresses).
const golden = `{"type":"result","timestamp":"2026-11-10T12:00:00Z",` +
	`"ping":{"jitter":0.512,"latency":8.25,"low":7.9,"high":9.1},` +
	`"download":{"bandwidth":117500000,"bytes":1100000000,"elapsed":9400,"latency":{"iqm":21.5,"low":9,"high":80,"jitter":3}},` +
	`"upload":{"bandwidth":40000000,"bytes":300000000,"elapsed":7500,"latency":{"iqm":48.25}},` +
	`"packetLoss":0,"isp":"Example ISP",` +
	`"interface":{"internalIp":"192.0.2.10","name":"eth9","macAddr":"02:00:00:00:00:01","isVpn":false,"externalIp":"203.0.113.7"},` +
	`"server":{"id":4242,"host":"speed.example","port":8080,"name":"Example Net","location":"Exampletown","country":"Nowhere","ip":"198.51.100.4"},` +
	`"result":{"id":"abc","url":"` + resultURL + `c/0000-test","persisted":true}}`

const limitPlain = "[2026-11-10 12:00:00.000] [error] Limit reached:\n" +
	"Too many requests received. You may run the Speedtest CLI on a single computer for personal, non-commercial use only.\n"

type bed struct {
	t    *testing.T
	home string
	deps Deps
	e    *Engine
	l    *Local
}

func accepted(in Install) Acceptance {
	return Acceptance{PersonalUse: true, Licence: true, Privacy: true, At: time.Unix(1, 0).UTC(),
		Version: in.Version, Archive: in.Archive, SummaryVersion: 1}
}

// newBed copies this test binary as the fake program "speedtest" (0755, pinned) and makes the engine.
func newBed(t *testing.T) *bed {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self) // #nosec G304 -- this test binary
	if err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(dir, "bin", "speedtest")
	if err := os.MkdirAll(filepath.Dir(prog), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prog, b, 0o700); err != nil { // #nosec G306,G703 -- the fake program in t.TempDir
		t.Fatal(err)
	}
	in := Install{Path: prog, Version: testVersion, Archive: [32]byte{7}, SHA256: sha256.Sum256(b)}
	home, tmp := filepath.Join(dir, "home"), filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := NewLocal(in, home, tmp, nmbclock.New(nil, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Install: in, Acceptance: accepted(in), Exec: l.Run,
		Addrs: func(string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil }}
	e, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	return &bed{t: t, home: home, deps: d, e: e, l: l}
}

func (b *bed) play(s scenario) {
	b.t.Helper()
	if err := os.MkdirAll(b.home, 0o700); err != nil {
		b.t.Fatal(err)
	}
	j, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(b.home, "scenario.json"), j, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) run(ctx context.Context) speed.Result {
	b.t.Helper()
	req := speed.Request{Clock: nmbclock.New(nil, nil), Budget: speed.Budget{Decided: true, Unlimited: true},
		Trigger: speed.TriggerPerson, Link: speed.Link{Name: "eth9"}}
	res, err := b.e.Run(ctx, req)
	if err != nil {
		b.t.Fatal(err)
	}
	return res
}

func (b *bed) started() bool {
	_, err := os.Stat(filepath.Join(b.home, "argv.txt"))
	return err == nil
}

func recordOf(t *testing.T, res speed.Result) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal(res.RawJSON, &m); err != nil {
		t.Fatalf("record: %v", err)
	}
	return m
}

func TestNoProgramBeforeAcceptance(t *testing.T) {
	b := newBed(t)
	for _, d := range []Deps{{Install: b.deps.Install}, {Install: b.deps.Install, Exec: b.l.Run}} {
		if _, err := New(d); !errors.Is(err, ErrTermsRequired) {
			t.Fatalf("New without acceptance: %v", err)
		}
	}
	// LOGFIX 7b: an acceptance without the install record (the Pi after a web withdraw and
	// accept) is "not installed", and both refusals carry their own row reason
	for _, d := range []Deps{{}, {Acceptance: b.deps.Acceptance, Exec: b.l.Run}} {
		if _, err := New(d); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("New without the install record: %v", err)
		}
	}
	var cr interface{ ConfigReason() speed.Reason }
	if !errors.As(ErrUnavailable, &cr) || cr.ConfigReason() != ReasonNotInstalled ||
		!errors.As(ErrTermsRequired, &cr) || cr.ConfigReason() != ReasonTermsNotAccepted {
		t.Fatal("refusal reasons")
	}
	if b.started() {
		t.Fatal("program started")
	}
}

func TestAcceptNeedsAllConfirmations(t *testing.T) {
	in := newBed(t).deps.Install
	for name, f := range map[string]func(*Acceptance){
		"personal": func(a *Acceptance) { a.PersonalUse = false }, "licence": func(a *Acceptance) { a.Licence = false },
		"privacy": func(a *Acceptance) { a.Privacy = false }, "time": func(a *Acceptance) { a.At = time.Time{} },
		"summary": func(a *Acceptance) { a.SummaryVersion = 0 },
	} {
		a := accepted(in)
		f(&a)
		if a.ValidFor(in) {
			t.Errorf("%s missing: still valid", name)
		}
	}
	if !accepted(in).ValidFor(in) {
		t.Fatal("full acceptance refused")
	}
}

func TestNewProgramVersionAsksAgain(t *testing.T) {
	in := newBed(t).deps.Install
	a := accepted(in)
	n := in
	n.Version = "1.3.0"
	if a.ValidFor(n) {
		t.Error("new version accepted")
	}
	n = in
	n.Archive[0] ^= 1
	if a.ValidFor(n) {
		t.Error("new archive accepted")
	}
}

func TestHashCheckedBeforeEveryStart(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: golden})
	if res := b.run(context.Background()); res.Reason != "" {
		t.Fatalf("first run: %q", res.Reason)
	}
	_ = os.Remove(filepath.Join(b.home, "argv.txt"))
	// a changed program in its place (a new file renamed over it: writing into a file that a
	// parallel test's fork still holds open fails with ETXTBSY)
	old, err := os.ReadFile(b.deps.Install.Path)
	if err != nil {
		t.Fatal(err)
	}
	next := b.deps.Install.Path + ".new"
	if err := os.WriteFile(next, append(old, 0), 0o500); err != nil { // #nosec G306 G703 -- the test's fake program
		t.Fatal(err)
	}
	if err := os.Rename(next, b.deps.Install.Path); err != nil {
		t.Fatal(err)
	}
	res := b.run(context.Background())
	if res.Reason != ReasonUnavailable || b.started() {
		t.Fatalf("changed binary: reason %q, started %v", res.Reason, b.started())
	}
}

func TestOnlyPinnedBinaryRuns(t *testing.T) {
	b := newBed(t)
	link := filepath.Join(filepath.Dir(b.deps.Install.Path), "link")
	if err := os.Symlink(b.deps.Install.Path, link); err != nil {
		t.Fatal(err)
	}
	in := b.deps.Install
	in.Path = link
	if verifyProgram(in) == nil {
		t.Error("a link was followed")
	}
	if err := os.Chmod(b.deps.Install.Path, 0o722); err != nil { // #nosec G302 -- the writable program under test
		t.Fatal(err)
	}
	if verifyProgram(b.deps.Install) == nil {
		t.Error("a world-writable program passed")
	}
}

func TestArgvFixed(t *testing.T) {
	base := "--format=json --progress=no --accept-license --accept-gdpr"
	for _, c := range []struct {
		iface string
		id    uint32
		want  string
	}{
		{"", 0, base}, {"eth0", 0, base + " --interface=eth0"}, {"eth0", 7, base + " --interface=eth0 --server-id=7"},
		{"", maxServerID + 1, base}, {"a b", 0, base}, {"../x", 0, base}, {"verylonginterfacename", 0, base},
	} {
		if got := strings.Join(argv(c.iface, c.id), " "); got != c.want {
			t.Errorf("argv(%q,%d) = %q", c.iface, c.id, got)
		}
	}
}

func TestEnvironmentAllowList(t *testing.T) {
	got := strings.Join(env("/s/home", "/s/tmp"), " ")
	if got != "HOME=/s/home XDG_CONFIG_HOME=/s/home/.config TMPDIR=/s/tmp LANG=C" {
		t.Fatalf("env %q", got)
	}
	b := newBed(t)
	b.play(scenario{Stdout: golden})
	b.run(context.Background())
	rec, _ := os.ReadFile(filepath.Join(b.home, "argv.txt")) // #nosec G304 -- the bed's own file
	if want := strings.Join(argv("eth9", 0), "\n"); string(rec) != want {
		t.Errorf("argv %q, want %q", rec, want)
	}
}

func TestParseGoldenResult(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: golden + "\n"})
	res := b.run(context.Background())
	if res.Reason != "" || res.DownBps == nil || *res.DownBps != 940_000_000 || res.UpBps == nil || *res.UpBps != 320_000_000 {
		t.Fatalf("result %+v", res)
	}
	if res.Usage != (speed.Usage{BytesDown: 1_100_000_000, BytesUp: 300_000_000}) || res.ServerIP != "198.51.100.4" || res.ServerPort != 8080 {
		t.Fatalf("usage/server %+v", res)
	}
	r := recordOf(t, res)
	for k, v := range map[string]any{"ping_us": 8250.0, "jitter_us": 512.0, "client_ip": "203.0.113.7", "isp_name": "Example ISP",
		"server_name": "Example Net", "server_host": "speed.example:8080", "server_location": "Exampletown, Nowhere",
		"bufferbloat_grade": "B", "result_url": resultURL + "c/0000-test", "loss_pct": 0.0} {
		if r[k] != v {
			t.Errorf("%s = %v, want %v", k, r[k], v)
		}
	}
}

func TestMissingServerFieldsAreNull(t *testing.T) {
	var m map[string]any
	_ = json.Unmarshal([]byte(golden), &m)
	m["server"] = map[string]any{"id": 4242, "port": 8080}
	j, _ := json.Marshal(m)
	b := newBed(t)
	b.play(scenario{Stdout: string(j)})
	r := recordOf(t, b.run(context.Background()))
	for _, k := range []string{"server_name", "server_host", "server_location", "server_ip"} {
		if r[k] != nil {
			t.Errorf("%s = %v, want null", k, r[k])
		}
	}
}

func TestBindMismatch(t *testing.T) {
	for name, f := range map[string]func(m map[string]any){
		"name": func(m map[string]any) { m["interface"].(map[string]any)["name"] = "wlan7" },
		"addr": func(m map[string]any) { m["interface"].(map[string]any)["internalIp"] = "192.0.2.99" },
	} {
		b := newBed(t)
		b.play(scenario{Stdout: mutate(t, f)})
		res := b.run(context.Background())
		if res.Reason != ReasonBindMismatch || res.DownBps != nil || res.UpBps != nil || res.Usage.BytesDown != 1_100_000_000 {
			t.Errorf("%s: %+v", name, res)
		}
		if r := recordOf(t, res); r["ping_us"] != nil || r["interface_name"] == nil {
			t.Errorf("%s: record %v", name, r)
		}
	}
}

func TestServerMismatchFlagged(t *testing.T) {
	b := newBed(t)
	b.e.deps.ServerID = 7
	b.play(scenario{Stdout: golden})
	r := recordOf(t, b.run(context.Background()))
	if r["requested_server_id"] != 7.0 || r["server_mismatch"] != true || r["server_id"] != 4242.0 {
		t.Fatalf("record %v", r)
	}
}

func TestUnknownServerClearError(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Exit: 2, Stdout: `{"type":"log","timestamp":"x","message":"Configuration - No servers defined (NoServersException)","level":"error"}`})
	if res := b.run(context.Background()); res.Reason != ReasonServerNotFound || res.Refused != nil {
		t.Fatalf("%+v", res)
	}
}

func TestOneDirectionIsNotOk(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: mutate(t, func(m map[string]any) { delete(m, "upload") })})
	res := b.run(context.Background())
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil || res.Up == nil || res.Up.Measured {
		t.Fatalf("%+v", res)
	}
}

func TestUnwritableHomeNoRun(t *testing.T) {
	b := newBed(t)
	if err := os.WriteFile(b.home, []byte("x"), 0o600); err != nil { // a file where the home should be
		t.Fatal(err)
	}
	if res := b.run(context.Background()); res.Reason != ReasonHomeUnwritable {
		t.Fatalf("%q", res.Reason)
	}
}

func TestRawRecordAllowList(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: golden})
	raw := string(b.run(context.Background()).RawJSON)
	for _, s := range []string{"macAddr", "02:00:00:00:00:01", "internalIp", "192.0.2.10"} {
		if strings.Contains(raw, s) {
			t.Errorf("record carries %q", s)
		}
	}
}

func TestRefusalIsOneFailedRun(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Exit: 173, Stderr: limitPlain})
	res := b.run(context.Background())
	if res.Reason != ReasonRefused || res.Refused == nil || res.Refused.Service != Code || res.DownBps != nil || res.UpBps != nil {
		t.Fatalf("%+v", res)
	}
	if r := recordOf(t, res); !strings.HasPrefix(r["ookla_message"].(string), "Limit reached") {
		t.Errorf("message %v", r["ookla_message"])
	}
}

func TestNoResultClass(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: mutate(t, func(m map[string]any) { delete(m, "upload"); delete(m, "download") })})
	if res := b.run(context.Background()); res.Reason != ReasonNoResult || res.DownBps != nil || res.UpBps != nil {
		t.Fatalf("%+v", res)
	}
}

func TestDeadlineKillsProgram(t *testing.T) {
	b := newBed(t)
	b.l.deadline, b.l.grace = 300*time.Millisecond, 200*time.Millisecond
	b.play(scenario{Hang: true, Stdout: golden}) // ignores SIGTERM: only the SIGKILL after the grace ends it
	clk := nmbclock.New(nil, nil)
	t0 := clk.Mono()
	res := b.run(context.Background())
	if took := clk.Mono().Sub(t0); res.Reason != speed.ReasonTimeout || res.DownBps != nil || took > 5*time.Second {
		t.Fatalf("%q after %v", res.Reason, took)
	}
}

func TestCancelAborts(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Hang: true, Stdout: golden})
	ctx, cancel := nmbclock.New(nil, nil).WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if res := b.run(ctx); res.Reason != speed.ReasonCancelled || res.DownBps != nil {
		t.Fatalf("%q", res.Reason)
	}
}

func TestOutputOverLimit(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: golden, Spew: stdoutMax})
	if res := b.run(context.Background()); res.Reason != ReasonBadOutput || res.DownBps != nil {
		t.Fatalf("%q", res.Reason)
	}
}

func TestBudgetUndecidedNoStart(t *testing.T) {
	b := newBed(t)
	b.play(scenario{Stdout: golden})
	res, _ := b.e.Run(context.Background(), speed.Request{Clock: nmbclock.New(nil, nil)})
	if res.Reason != speed.ReasonBudgetUndecided || b.started() {
		t.Fatalf("%q started %v", res.Reason, b.started())
	}
}
