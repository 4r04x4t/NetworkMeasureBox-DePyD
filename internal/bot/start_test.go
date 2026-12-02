package bot

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

// stepClock is the fake clock with a ticker the test hands each tick to: the loop takes a tick
// only when it is back at its select, so after step returned the tick before it is done.
type stepClock struct {
	*tclock.FakeClock
	ticks chan time.Time
}

func (c stepClock) NewTicker(time.Duration) clock.Ticker { return stepTicker{c.ticks} }

type stepTicker struct{ c chan time.Time }

func (t stepTicker) C() <-chan time.Time { return t.c }
func (stepTicker) Stop()                 {}
func (stepTicker) Reset(time.Duration)   {}

// dbed is a whole bot: the start of cmd/nmb-bot with the machine replaced: nmb.conf and the
// secret file in folders of the test user, the fake nmbd on a real control socket, the fake
// Telegram behind the dial function, and recorders in the place of the privilege steps.
type dbed struct {
	t      *testing.T
	clk    stepClock
	f      *bottest.FakeTelegram
	nmbd   *bottest.FakeNmbd
	conf   string // the settings folder
	secret string // the secret file's path
	out    *syncBuf
	errOut *syncBuf
	stop   chan os.Signal
	order  []string // the start's steps in the order they ran
	locked bool
	// lockErr makes Lock fail; dialSaid replaces the connection; roots is the roots file.
	lockErr  error
	dialSaid tg.Outcome
	roots    []byte
	rootsWhy secret.Reason
	gotRoots []byte
	done     chan int
	hung     context.Context
}

func me() secret.Owner {
	return secret.Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid())} // #nosec G115 -- ids fit uint32
}

// newDaemonBed makes the bed; conf is nmb.conf's text ("" for no file), secretText the secret
// file's ("" for none).
func newDaemonBed(t *testing.T, conf, secretText string) *dbed {
	t.Helper()
	d := &dbed{t: t, clk: stepClock{tclock.New(start, nil), make(chan time.Time)}, f: &bottest.FakeTelegram{},
		out: &syncBuf{}, errOut: &syncBuf{}, stop: make(chan os.Signal, 1), rootsWhy: secret.ReasonMissing,
		hung: tier.RealDeadline(t, hangLimit)}
	dir := filepath.Join(t.TempDir(), "nmb")
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	d.conf, d.secret = dir, filepath.Join(dir, "bot-secret")
	if conf != "" {
		d.write(filepath.Join(dir, speedconf.FileName), conf, 0o644)
	}
	if secretText != "" {
		d.write(d.secret, secretText, 0o600)
	}
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	if d.nmbd, err = bottest.StartNmbd(d.clk, run, idle()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.nmbd.Stop)
	return d
}

func (d *dbed) write(path, text string, mode os.FileMode) {
	d.t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		d.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		d.t.Fatal(err)
	}
}

const (
	confOn = "[telegram]\nenabled = true\n"
)

func twoChats() string { return bottest.SecretFile("chat_ids = 4242,4243") }

// start is the bed's Start: every step notes itself in order.
func (d *dbed) start() Start {
	note := func(step string) { d.order = append(d.order, step) }
	folder := nmbdlink.Folder{Root: d.nmbd.Root, RootRule: statefile.DirRule{UID: d.nmbd.UID, GID: statefile.AnyGroup},
		Name: d.nmbd.Name, Rule: statefile.DirRule{UID: d.nmbd.UID, GID: statefile.AnyGroup, Mode: 0o750}}
	return Start{Stdout: d.out, Stderr: d.errOut, Clock: d.clk, Pid: 4711, Stop: d.stop,
		Conf: func() speedconf.Settings {
			note("conf")
			return speedconf.Read(speedconf.Source{Folder: d.conf, Owner: me().UID})
		},
		Secret: func() (secret.Settings, secret.Reason) {
			note("secret")
			return secret.Read(d.secret, me())
		},
		RootsFile: func() ([]byte, secret.Reason) {
			note("roots")
			return d.roots, d.rootsWhy
		},
		Lock: func() error {
			note("lock")
			if d.lockErr == nil {
				d.locked = true
			}
			return d.lockErr
		},
		Network: func(roots []byte) (tg.DialFunc, error) {
			note("network")
			d.gotRoots = roots
			return Guard(func() error {
				if !d.locked {
					d.t.Error("a dial before the lock")
					return errPlanted
				}
				return nil
			}, d.dial), nil
		},
		Status: func(ctx context.Context) (watch.Snapshot, bool) {
			if !d.locked {
				d.t.Error("nmbd asked before the lock")
			}
			return nmbdlink.Ask(ctx, d.clk, folder)
		},
	}
}

func (d *dbed) dial(ctx context.Context) (net.Conn, tg.Outcome) {
	if d.dialSaid != "" {
		return nil, d.dialSaid
	}
	conn, err := d.f.Dial(ctx)
	if err != nil {
		return nil, tg.Offline
	}
	return conn, tg.OK
}

// launch runs the daemon on its own goroutine.
func (d *dbed) launch() {
	d.done = make(chan int, 1)
	s := d.start()
	go func() { d.done <- Daemon(s) }()
}

// step moves the clock by a second and hands the loop its tick. When it returns, every tick
// before this one is done.
func (d *dbed) step() {
	d.t.Helper()
	d.clk.Advance(TickPeriod)
	select {
	case d.clk.ticks <- d.clk.Wall():
	case code := <-d.done:
		d.done <- code
		d.t.Fatalf("the daemon returned %d while it was stepped\n%s%s", code, d.out.String(), d.errOut.String())
	case <-d.hung.Done():
		d.t.Fatal("the daemon takes no tick")
	}
}

// until steps the daemon until cond holds (the record is asked for every 15 s, a request is
// made on a tick of its own: a condition is waited for, never read once).
func (d *dbed) until(what string, cond func() bool) {
	d.t.Helper()
	for range 600 {
		if cond() {
			return
		}
		d.step()
	}
	d.t.Fatalf("after 10 minutes of the clock: not %s\n%s", what, d.out.String())
}

// wait is the daemon's exit code.
func (d *dbed) wait() int {
	d.t.Helper()
	select {
	case code := <-d.done:
		return code
	case <-d.hung.Done():
		d.t.Fatal("the daemon did not return")
		return -1
	}
}

// outage makes the fake nmbd show a new ended outage.
func (d *dbed) outage(n int) {
	d.t.Helper()
	r := idle()
	r["outage_last"] = endedOutage(n, time.Minute)
	if err := d.nmbd.Set(r); err != nil {
		d.t.Fatal(err)
	}
}

// B-R24: without "[telegram] enabled = true" the bot opens nothing, writes nothing and exits 0.
func TestOffByDefault(t *testing.T) {
	for _, conf := range []string{"", "[telegram]\nenabled = false\n", "[web]\nenabled = true\n", "[telegram]\nenabled = maybe\n", "[Telegram]\nenabled = true\n"} {
		d := newDaemonBed(t, conf, twoChats())
		if code := Daemon(d.start()); code != ExitOK {
			t.Errorf("%q: exit %d", conf, code)
		}
		dials, _, _ := d.f.Counts()
		if strings.Join(d.order, " ") != "conf" || d.out.String() != "" || d.errOut.String() != "" || dials != 0 || d.nmbd.Calls() != 0 {
			t.Errorf("%q: steps %v, output %q %q, %d dials", conf, d.order, d.out.String(), d.errOut.String(), dials)
		}
	}
}

// B-R23 (KF-0191, rule R-TG): enabled without a usable secret file: one warning line with the
// reason code, exit 0, no lock, no socket.
func TestEnabledWithoutSecret(t *testing.T) {
	cases := map[string]string{
		"":                               "missing",
		bottest.SecretFile():             "no_chat_ids",
		"chat_ids = 4242\n":              "no_token",
		twoChats() + "password = x\n":    "unknown_key",
		twoChats() + "commands = true\n": "bad_commands",
	}
	for text, reason := range cases {
		d := newDaemonBed(t, confOn, text)
		if code := Daemon(d.start()); code != ExitOK {
			t.Errorf("%s: exit %d", reason, code)
		}
		lines := strings.Split(strings.TrimSpace(d.out.String()), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], `"level":"warn","comp":"bot","event":"bot_refused_no_secret","values":{"reason":"`+reason+`"}`) {
			t.Errorf("%s: output %q", reason, d.out.String())
		}
		if dials, _, _ := d.f.Counts(); strings.Join(d.order, " ") != "conf secret" || dials != 0 || d.nmbd.Calls() != 0 {
			t.Errorf("%s: steps %v, %d dials", reason, d.order, dials)
		}
	}
	// a secret file with a wrong mode is no secret file
	d := newDaemonBed(t, confOn, twoChats())
	if err := os.Chmod(d.secret, 0o640); err != nil { // #nosec G302 -- the mode under test
		t.Fatal(err)
	}
	if code := Daemon(d.start()); code != ExitOK || !strings.Contains(d.out.String(), `"reason":"mode"`) {
		t.Errorf("mode 0640: exit %d, %q", code, d.out.String())
	}
}

// B-R03, attack test 4: a token and chat ids in nmb.conf are named in one warning and never
// used: without the secret file the bot does not start, and with it every request carries the
// secret file's token.
func TestTokenInNmbConfIsRefused(t *testing.T) {
	conf := confOn + "token = " + bottest.OtherToken() + "\nallowed_chat_ids = 4243\n"
	d := newDaemonBed(t, conf, "")
	if code := Daemon(d.start()); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	out := d.out.String()
	if !strings.Contains(out, `"event":"bot_secret_in_conf"`) || !strings.Contains(out, `"event":"bot_refused_no_secret","values":{"reason":"missing"}`) ||
		strings.Count(out, "\n") != 2 {
		t.Errorf("output %q", out)
	}
	if dials, _, _ := d.f.Counts(); dials != 0 || bottest.Leak(out+d.errOut.String()) != "" {
		t.Errorf("%d dials; the conf's token in the output: %v", dials, bottest.Leak(out) != "")
	}
	d = newDaemonBed(t, conf, bottest.SecretFile("chat_ids = 4242"))
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	d.until("a message", func() bool { return len(d.f.Sends()) >= 1 })
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, r := range d.f.Requests() {
		if !r.TokenOK || r.OtherTokenOK || r.ChatID != bottest.ChatA {
			t.Errorf("a request with the conf's token or chat: %s to %d", r.Line, r.ChatID)
		}
	}
	if !strings.Contains(d.out.String(), `"event":"bot_secret_in_conf"`) || bottest.Leak(d.out.String()) != "" {
		t.Errorf("output %q", d.out.String())
	}
}

// B-R13, attack test 5 (TestNoDialAsRoot, TestNoNetworkBeforeFilter): the start reads its
// files, then locks, and only then is the network made; nmbd is asked and Telegram dialled
// after the lock only. A lock that fails ends the start: no network, no status call, exit 1.
func TestNoNetworkBeforeFilter(t *testing.T) {
	d := newDaemonBed(t, confOn, twoChats())
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	d.until("two messages", func() bool { return len(d.f.Sends()) >= 2 })
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if got := strings.Join(d.order, " "); got != "conf secret roots lock network" {
		t.Errorf("the start's order: %s", got)
	}
	d = newDaemonBed(t, confOn, twoChats())
	d.lockErr = errPlanted
	if code := Daemon(d.start()); code != ExitFailure {
		t.Errorf("a failed lock: exit %d", code)
	}
	dials, _, _ := d.f.Counts()
	if got := strings.Join(d.order, " "); got != "conf secret roots lock" || dials != 0 || d.nmbd.Calls() != 0 {
		t.Errorf("after a failed lock: steps %s, %d dials, %d status calls", got, dials, d.nmbd.Calls())
	}
	if out := d.out.String(); !strings.Contains(out, `"event":"bot_start_failed","values":{"reason":"not_locked"}`) || strings.Contains(out, "planted") {
		t.Errorf("output %q", out)
	}
}

// B-R13 (TestNoDialAsRoot): the guarded dial function makes no connection while its check
// fails (the profile's check: the proof of the drop, the proof of the filter, uid not 0).
func TestNoDialAsRoot(t *testing.T) {
	dialled := 0
	dial := func(context.Context) (net.Conn, tg.Outcome) {
		dialled++
		return nil, tg.Untrusted
	}
	root := true
	guarded := Guard(func() error {
		if root {
			return errPlanted
		}
		return nil
	}, dial)
	if conn, out := guarded(context.Background()); conn != nil || out != tg.Offline || dialled != 0 {
		t.Fatalf("as root: %v %s, %d dials", conn, out, dialled)
	}
	root = false
	if _, out := guarded(context.Background()); out != tg.Untrusted || dialled != 1 {
		t.Fatalf("after the drop: %s, %d dials", out, dialled)
	}
	if conn, out := Guard(nil, dial)(context.Background()); conn != nil || out != tg.Offline || dialled != 1 {
		t.Error("a guard without a check dials")
	}
}

// Brief D5: the roots file's bytes reach the network step; a roots file that is refused ends
// the start before the lock's network step.
func TestRootsFileAtStart(t *testing.T) {
	d := newDaemonBed(t, confOn, twoChats())
	d.roots, d.rootsWhy = []byte("PEM"), ""
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK || string(d.gotRoots) != "PEM" {
		t.Errorf("exit %d, roots %q", code, d.gotRoots)
	}
	d = newDaemonBed(t, confOn, twoChats())
	d.rootsWhy = secret.ReasonMode
	if code := Daemon(d.start()); code != ExitFailure || strings.Join(d.order, " ") != "conf secret roots" ||
		!strings.Contains(d.out.String(), `"reason":"roots_refused"`) {
		t.Errorf("a refused roots file: exit %d, steps %v, %q", code, d.order, d.out.String())
	}
}
