package routerd

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/status"
)

// memberOrder is the members of details in the order of brief 3.5, as text: the list under
// test is not taken from the code.
const memberOrder = "profile pid uptime_s starts unclean sandbox seccomp_default gomaxprocs mem_limit_bytes gc_percent " +
	"rss_kb vm_data_kb go_sys_kb go_heap_kb clock_synced clock_sync_source log_write_errors revision commit_time"

// fullDeps are the bed's dependencies with every source of a details member given.
func (b *bed) fullDeps() Deps {
	d := b.deps()
	d.ClockSynced = func() (bool, bool) { return true, true }
	d.ClockSyncSource = func() string { return SyncSourceNTPD }
	d.Build = fakeBuild
	return d
}

// startWith runs the daemon with the given dependencies and waits for its start lines.
func (b *bed) startWith(d Deps) <-chan int {
	b.t.Helper()
	before, _ := b.out.count(lastStartLine)
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		b.t.Fatalf("the daemon did not reach its loop: %v (stderr %q)", err, b.errOut.String())
	}
	b.waitCount(lastStartLine, before+1)
	return done
}

// detailNames are the names of the details members of a JSON answer, in their order.
func detailNames(t *testing.T, out string) []string {
	t.Helper()
	i := strings.Index(out, `"details":{`)
	if i < 0 {
		t.Fatalf("no details in %s", out)
	}
	dec := json.NewDecoder(strings.NewReader(out[i+len(`"details":`):]))
	var names []string
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tok.(string))
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

// B-R21 (F-04c 3.10.4; brief 3.5): the record the daemon serves, byte for byte as the client
// prints it as JSON: component nmbd, max_age_ms 15000, state ok, seq 2 (starting was 1), the
// boot stamp of the clock, the restart reason and time, no errors, no version member (C-05's
// function is not there; never a placeholder), and the details members of the brief.
func TestStatusRecordGolden(t *testing.T) {
	b := newBed(t)
	done := b.startWith(b.fullDeps())
	ms := "1795168800123" // testStart, in ms
	want := `{"known":true,"record":{"format":"nmb-status/1","component":"nmbd","state":"ok","seq":2,"as_of_ts":` + ms +
		`,"as_of_mono":11231000,"boot":"` + bootOf(1) + `","max_age_ms":15000,"level":"info","last_restart":{"reason":"unknown","ts":` + ms +
		`},"errors":[],"details":{"profile":"router","pid":4242,"uptime_s":0,"starts":1,"unclean":0,"sandbox":"installed",` +
		`"seccomp_default":"errno","gomaxprocs":1,"mem_limit_bytes":5242880,"gc_percent":50,"rss_kb":4321,"vm_data_kb":9876,` +
		`"go_sys_kb":3456,"go_heap_kb":789,"clock_synced":true,"clock_sync_source":"ntpd","log_write_errors":0,"revision":"0123456789ab",` +
		`"commit_time":"2026-11-20T09:00:00Z"}}}` + "\n"
	if testStart().UnixMilli() != 1795168800123 {
		t.Fatalf("the test's start is %d ms", testStart().UnixMilli())
	}
	code, out, errOut := b.ask(true)
	if code != ExitOK || out != want || errOut != "" {
		t.Fatalf("exit %d, stderr %q\n got %s\nwant %s", code, errOut, out, want)
	}
	if got := strings.Join(detailNames(t, out), " "); got != memberOrder {
		t.Fatalf("details members:\n got %s\nwant %s", got, memberOrder)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// B-R21: "the details members and nothing else". With every source the members are exactly
// the brief's 18; a member whose source is not there or does not know (no memory reader, no
// clock-sync answer, no build information, no proof's answer, an unknown boot's counters) is
// left out, never 0, false or a placeholder; and no member is ever one outside the list
// (planted: a host name added).
func TestStatusMembersAndNothingElse(t *testing.T) {
	all := strings.Fields(memberOrder)
	cases := []struct {
		name    string
		change  func(d *Deps)
		without []string
	}{
		{"every source", func(*Deps) {}, nil},
		{"no memory reader", func(d *Deps) { d.Memory = nil },
			[]string{"gomaxprocs", "mem_limit_bytes", "gc_percent", "rss_kb", "vm_data_kb", "go_sys_kb", "go_heap_kb"}},
		{"a memory reader that knows nothing", func(d *Deps) { d.Memory = func() Memory { return Memory{} } },
			[]string{"gomaxprocs", "mem_limit_bytes", "gc_percent", "rss_kb", "vm_data_kb", "go_sys_kb", "go_heap_kb"}},
		{"no memory limit set", func(d *Deps) {
			d.Memory = func() Memory { m := fixedMemory(); m.memLimitB = figure{}; return m }
		}, []string{"mem_limit_bytes"}},
		{"no clock-sync reader", func(d *Deps) { d.ClockSynced = nil }, []string{"clock_synced"}},
		{"the clock-sync state cannot be read", func(d *Deps) { d.ClockSynced = func() (bool, bool) { return true, false } }, []string{"clock_synced"}},
		{"no clock-sync source reader", func(d *Deps) { d.ClockSyncSource = nil }, []string{"clock_sync_source"}},
		{"no build information", func(d *Deps) { d.Build = nil }, []string{"revision", "commit_time"}},
		{"build information without a revision", func(d *Deps) { d.Build = fakeInfoOnly }, []string{"revision", "commit_time"}},
		{"no proof's answer (the trace helper)", func(d *Deps) { d.seccompDefault = "" }, []string{"seccomp_default"}},
		{"no profile", func(d *Deps) { d.Profile = "" }, []string{"profile"}},
	}
	for _, c := range cases {
		b := newBed(t)
		d := b.fullDeps()
		c.change(&d)
		done := b.startWith(d)
		_, out, _ := b.ask(true)
		var want []string
		for _, name := range all {
			if !contains(c.without, name) {
				want = append(want, name)
			}
		}
		if got := detailNames(t, out); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: details members\n got %v\nwant %v", c.name, got, want)
		}
		if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
			t.Fatalf("%s: exit %d", c.name, code)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// B-R21 (brief 3.1 point 5, 3.5): the record is touched every 5 s (as_of moves, seq stays, the
// details stay) and published with fresh figures every third tick (seq up by one, uptime_s
// 15). The uptime is on the monotonic clock: a wall clock that steps a year changes nothing.
func TestStatusTouchedEveryTickPublishedEveryThird(t *testing.T) {
	b := newBed(t)
	done := b.start()
	first := b.record()
	if first.Record["seq"] != float64(2) || first.Record["max_age_ms"] != float64(15000) || first.details()["uptime_s"] != float64(0) {
		t.Fatalf("the first record: %v", first.Record)
	}
	b.clk.StepWall(365 * 24 * time.Hour)
	mono := first.Record["as_of_mono"].(float64)
	for tick := 1; tick <= 6; tick++ {
		a := b.tick()
		wantSeq, wantUptime := float64(2+tick/3), float64(15*(tick/3))
		if a.Record["as_of_mono"] != mono+float64(5000*tick) || a.Record["seq"] != wantSeq || a.details()["uptime_s"] != wantUptime {
			t.Fatalf("after tick %d: as_of_mono %v (first %v), seq %v (want %v), uptime_s %v (want %v)", tick,
				a.Record["as_of_mono"], mono, a.Record["seq"], wantSeq, a.details()["uptime_s"], wantUptime)
		}
		if a.Record["state"] != "ok" {
			t.Fatalf("after tick %d: state %v", tick, a.Record["state"])
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// rawCall calls one verb on the bed's control socket with the transport's own client and
// returns the error code ("" for an answer).
func (b *bed) rawCall(verb string) ipc.Code {
	b.t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	ctx := context.Background()
	cl, err := ipc.Dial(ctx, b.clk, ipc.ComponentTarget(dir, b.uid), nil)
	if err != nil {
		b.t.Fatalf("dial: %v", err)
	}
	defer func() { _ = cl.Close() }()
	var raw json.RawMessage
	return ipc.CodeOf(cl.Call(ctx, verb, struct{}{}, &raw))
}

// B-R22 (F-04c 3.10.2; brief 3.5): the verb table of the control socket is status.get and
// nothing else: status.watch is not served, and neither is any other verb of the contract.
func TestStatusVerbTable(t *testing.T) {
	b := newBed(t)
	done := b.start()
	if code := b.rawCall("status.get"); code != "" {
		t.Errorf("status.get: %s, want an answer", code)
	}
	for _, verb := range []string{"status.watch", "log.follow", "log.level", "config.get", "debug.stacks", "speed.hold", "status.set"} {
		if code := b.rawCall(verb); code != ipc.CodeUnknownVerb {
			t.Errorf("%s: %q, want unknown_verb", verb, code)
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// B-R22 (brief 3.5), the unit stand-in for two users: the peer's uid, as the kernel gives it,
// is looked up in the profile's table. A uid with a row is answered, whichever of the two
// components it hosts; a uid without a row hosts nothing and is refused (the client then
// shows unknown, no_answer), and the daemon's log names the refusal with that uid, in one
// line per kind at its next tick. Planted: a resolver that answers every uid.
func TestStatusUIDTable(t *testing.T) {
	for _, comp := range []string{Component, RootComponent} {
		b := newBed(t)
		d := b.deps()
		d.Peers = PeerTable{b.uid: comp}
		done := b.startWith(d)
		if code, out, errOut := b.ask(false); code != ExitOK || !strings.HasPrefix(out, "daemon: ok\n") {
			t.Errorf("a peer that hosts %s: exit %d, %q, stderr %q", comp, code, out, errOut)
		}
		b.stop(done, syscall.SIGTERM)
	}
	for name, table := range map[string]PeerTable{"an empty table": {}, "no table": nil,
		"rows of other uids": {b0uid() + 1: Component, b0uid() + 2: RootComponent}, "a row without a component": {b0uid(): ""}} {
		b := newBed(t)
		d := b.deps()
		d.Peers = table
		done := b.startWith(d)
		code, out, errOut := b.ask(false)
		if code != ExitFailure || out != "daemon: unknown\nreason: no_answer\n" || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want unknown, no_answer", name, code, out, errOut)
		}
		b.clk.Advance(TickPeriod)
		b.waitCount(`"event":"ipc_refused"`, 1)
		b.waitCount(`"event":"ipc_peer_unknown"`, 1) // written after it: one line per kind, in the kinds' order
		lines := b.lines()
		for _, event := range []string{"ipc_peer_unknown", "ipc_refused"} {
			v := values(t, lineOf(t, lines, event))
			if v["uid"] != float64(b.uid) || v["count"] != float64(1) {
				t.Errorf("%s: the %s line: %v", name, event, v)
			}
		}
		if v := values(t, lineOf(t, lines, "ipc_refused")); v["verb"] != "status.get" || v["code"] != "refused" {
			t.Errorf("%s: the ipc_refused line: %v", name, v)
		}
		b.stop(done, syscall.SIGTERM)
	}
}

// b0uid is the uid of the test's user.
func b0uid() uint32 { return ownUID() }

// The table itself (peers.go): one component per row, nothing for any other uid.
func TestPeerTable(t *testing.T) {
	table := PeerTable{372: Component, 0: RootComponent}
	for uid, want := range map[uint32]string{372: "nmbd", 0: "priv"} {
		if got, err := table.ComponentOf(uid); err != nil || !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("uid %d: %v, %v", uid, got, err)
		}
	}
	for _, uid := range []uint32{1, 371, 373, 1000, 65534, 1<<32 - 1} {
		if got, err := table.ComponentOf(uid); err == nil || got != nil {
			t.Errorf("uid %d hosts %v", uid, got)
		}
	}
	var none PeerTable
	if got, err := none.ComponentOf(0); err == nil || got != nil {
		t.Errorf("the nil table: %v, %v", got, err)
	}
}

// Brief 3.7: while the boot id cannot be read the daemon stays up and serves, status.get
// answers unavailable with the reason boot_unknown, and the client shows unknown with that
// reason; no record without its stamp leaves the daemon.
func TestStatusWithUnknownBoot(t *testing.T) {
	b := newBed(t)
	d := b.deps()
	d.Clock = bootless{b.clk}
	done := b.startWith(d)
	code, out, errOut := b.ask(false)
	if code != ExitFailure || out != "daemon: unknown\nreason: boot_unknown\n" || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, _ := b.ask(true); code != ExitFailure || out != `{"known":false,"reason":"boot_unknown"}`+"\n" {
		t.Fatalf("as JSON: exit %d, %q", code, out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The state at the stop: the last record a client can get says stopping, and after the stop
// nothing answers.
func TestStatusStoppingThenNoAnswer(t *testing.T) {
	b := newBed(t)
	done := b.start()
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	code, out, errOut := b.ask(false)
	if code != ExitFailure || out != "daemon: unknown\nreason: no_answer\n" || errOut != "nmbd: status_unreachable: unavailable\n" {
		t.Fatalf("after the stop: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := status.StateStopping; got != "stopping" {
		t.Fatalf("state %q", got)
	}
}
