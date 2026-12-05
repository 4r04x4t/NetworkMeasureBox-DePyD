//go:build !router

package general

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

// apiRec is an API that records the sends and the time of each.
type apiRec struct {
	clk   *tclock.FakeClock
	mu    sync.Mutex
	sends []time.Duration
	chats []int64
	start time.Time
	reply []tg.Result
}

func (a *apiRec) GetMe(context.Context) (tgapi.Me, tg.Result) {
	return tgapi.Me{}, tg.Result{Outcome: tg.OK}
}
func (a *apiRec) GetUpdates(context.Context, int64, time.Duration) (tgapi.Batch, tg.Result) {
	return tgapi.Batch{}, tg.Result{Outcome: tg.OK}
}
func (a *apiRec) Connected() bool { return true }
func (a *apiRec) SendKeyboard(ctx context.Context, chat int64, text string, _ tgapi.Keyboard) tg.Result {
	return a.SendMessage(ctx, chat, text)
}
func (a *apiRec) AnswerCallback(context.Context, string) tg.Result { return tg.Result{Outcome: tg.OK} }
func (a *apiRec) Close()                                           {}
func (a *apiRec) SendMessage(_ context.Context, chat int64, _ string) tg.Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sends = append(a.sends, a.clk.Wall().Sub(a.start))
	a.chats = append(a.chats, chat)
	if len(a.reply) > 0 {
		r := a.reply[0]
		a.reply = a.reply[1:]
		return r
	}
	return tg.Result{Outcome: tg.OK}
}

func logger(clk *tclock.FakeClock, w *bytes.Buffer) *bot.Logger {
	return bot.NewLogger(&lockedBuf{b: w}, clk, 1)
}

type lockedBuf struct {
	mu sync.Mutex
	b  *bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// drive advances the clock in steps while done is open.
func drive(t *testing.T, clk *tclock.FakeClock, step time.Duration, done <-chan struct{}) {
	t.Helper()
	for range 10000 {
		select {
		case <-done:
			return
		default:
		}
		if clk.BlockUntilWaiters(1, 100*time.Millisecond) == nil {
			clk.Advance(step)
		}
	}
	t.Fatal("not done")
}

// Brief S-11 4.1 point 8: one message per second per chat, PerSecond in all; a 429 waits its
// retry_after and sends once more.
func TestPace(t *testing.T) {
	clk := tclock.New(bottest.APIDate(), nil)
	api := &apiRec{clk: clk, start: bottest.APIDate()}
	var out bytes.Buffer
	p := NewPaced(api, clk, Pace{ChatGap: time.Second, PerSecond: 3}, logger(clk, &out))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 3 {
			p.SendMessage(context.Background(), bottest.ChatA, "a"+strconv.Itoa(i))
		}
		for c := range int64(4) {
			p.SendMessage(context.Background(), 100+c, "b")
		}
	}()
	drive(t, clk, 50*time.Millisecond, done)
	api.mu.Lock()
	sends := slices.Clone(api.sends)
	api.mu.Unlock()
	if len(sends) != 7 {
		t.Fatalf("%d sends", len(sends))
	}
	for i := 1; i < 3; i++ {
		if gap := sends[i] - sends[i-1]; gap < time.Second {
			t.Errorf("same chat %v apart", gap)
		}
	}
	for i := 3; i+3 < len(sends); i++ {
		if sends[i+3]-sends[i] < time.Second {
			t.Errorf("more than 3 in a second: %v", sends)
		}
	}
	api.mu.Lock()
	api.reply = []tg.Result{{Outcome: tg.RateLimited, RetryAfter: 7 * time.Second}}
	api.start = clk.Wall()
	api.sends = nil
	api.mu.Unlock()
	done2 := make(chan struct{})
	var r tg.Result
	go func() { defer close(done2); r = p.SendMessage(context.Background(), 200, "c") }()
	drive(t, clk, 500*time.Millisecond, done2)
	if r.Outcome != tg.OK || len(api.sends) != 2 || api.sends[1]-api.sends[0] < 7*time.Second {
		t.Fatalf("after 429: %v %v", r, api.sends)
	}
}

// fakeNmbd answers the daemon.
type fakeNmbd struct{ runs int }

func (f *fakeNmbd) Status(context.Context) (watch.Snapshot, bool) {
	return watch.Snapshot{Line: "up", ClockSynced: true, Pid: 1, Starts: 1}, true
}
func (f *fakeNmbd) Results(context.Context, int64) ([]nmbdctl.SpeedRow, error) { return nil, nil }
func (f *fakeNmbd) Outages(context.Context) ([]nmbdctl.OutageRow, *nmbdctl.OutageRow, error) {
	return nil, nil, nil
}
func (f *fakeNmbd) Ping(context.Context) ([]nmbdctl.PingRow, bool)   { return nil, true }
func (f *fakeNmbd) Paused(context.Context) ([]nmbdctl.Paused, error) { return nil, nil }
func (f *fakeNmbd) Run(context.Context, string) (nmbdctl.Started, error) {
	f.runs++
	return nmbdctl.Started{JobID: 1}, nil
}
func (f *fakeNmbd) Job(context.Context, int64) (nmbdctl.Job, error) {
	return nmbdctl.Job{ID: 1, State: "running"}, nil
}

func settings(t *testing.T) secret.Settings {
	t.Helper()
	s, why := secret.Parse([]byte(bottest.SecretFile("chat_ids = 4242", "language = en", "name = Box")))
	if why != "" {
		t.Fatal(why)
	}
	return s
}

// The daemon against the fake Telegram: getMe, then the long poll; the owner's /status is
// answered, a stranger is told its id, a group gets nothing, nothing is run without a command,
// a stop ends it with 0, and neither the log nor a request body holds the token outside the
// path.
func TestDaemonAgainstFakeTelegram(t *testing.T) {
	f := bottest.StartAPI(bottest.Token())
	defer f.Close()
	set := settings(t)
	clk := tclock.New(bottest.APIDate(), nil)
	var out bytes.Buffer
	stop := make(chan os.Signal, 1)
	n := &fakeNmbd{}
	d := Deps{Clock: clk, API: tgapi.NewAt(clk, f.Server.URL, f.Server.Client(), set.Token, "test"), Nmbd: n, Settings: set,
		Log: logger(clk, &out), Stop: stop, Pace: Pace{}, Location: time.UTC}
	code := make(chan int, 1)
	go func() { code <- Run(d) }()
	date := bottest.APIDate().Unix()
	f.Queue(`[{"update_id":10,"message":{"message_id":1,"date":` + strconv.FormatInt(date, 10) + `,"chat":{"id":4242,"type":"private"},"from":{"id":4242,"is_bot":false},"text":"/status@nmb_test_bot"}},` +
		`{"update_id":11,"message":{"message_id":2,"date":` + strconv.FormatInt(date, 10) + `,"chat":{"id":4243,"type":"private"},"from":{"id":4243,"is_bot":false,"language_code":"hu"},"text":"/test"}},` +
		`{"update_id":12,"message":{"message_id":3,"date":` + strconv.FormatInt(date, 10) + `,"chat":{"id":-5,"type":"group"},"from":{"id":4242,"is_bot":false},"text":"/test"}}]`)
	ctx := tier.RealDeadline(t, hangLimit)
	if !f.Wait(ctx, func() bool { return len(f.Sent()) >= 2 && f.Polls() >= 1 }) {
		t.Fatalf("answers %+v", f.Sent())
	}
	stop <- syscall.SIGTERM
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit %d", c)
		}
	case <-ctx.Done():
		t.Fatal("no stop")
	}
	checkDaemonAnswers(t, f, n)
	checkNoTokenLeak(t, f, out.String())
}

// checkDaemonAnswers: the owner got the status, the stranger its id, the group nothing, and no
// job was run.
func checkDaemonAnswers(t *testing.T, f *bottest.FakeAPI, n *fakeNmbd) {
	t.Helper()
	sent := f.Sent()
	if len(sent) != 2 || n.runs != 0 {
		t.Fatalf("sent %+v, runs %d", sent, n.runs)
	}
	byChat := map[int64]string{}
	for _, s := range sent {
		byChat[s.ChatID] = s.Text
	}
	if !strings.Contains(byChat[4242], "Box: status") || !strings.Contains(byChat[4243], "4243") || !strings.Contains(byChat[4243], "nincs engedélyezve") {
		t.Fatalf("answers %+v", byChat)
	}
}

// checkNoTokenLeak: the token is only in the request paths, and the log holds neither it nor
// a chat id.
func checkNoTokenLeak(t *testing.T, f *bottest.FakeAPI, log string) {
	t.Helper()
	methods, paths := f.Requests()
	if methods[0] != "getMe" || !slices.Contains(methods, "getUpdates") {
		t.Errorf("methods %v", methods)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/bot"+bottest.Token()+"/") {
			t.Errorf("path %q", p)
		}
	}
	if leak := bottest.Leak(log); leak != "" {
		t.Errorf("log holds %q", leak)
	}
	for _, id := range []string{"4242", "4243"} {
		if strings.Contains(log, id) {
			t.Errorf("log holds chat id %s", id)
		}
	}
}

// hangLimit bounds a test that waits for the fake server.
const hangLimit = 30 * time.Second

// A refused token stops the polling for an hour; a conflict for a minute; other failures back
// off from 2 s by 1.5 to 60 s.
func TestBackoff(t *testing.T) {
	steps := []time.Duration{}
	b := time.Duration(0)
	for range 12 {
		b = nextBackoff(b)
		steps = append(steps, b)
	}
	if steps[0] != 2*time.Second || steps[1] != 3*time.Second || steps[11] != time.Minute {
		t.Fatalf("steps %v", steps)
	}
	for _, tc := range []struct {
		r    tg.Result
		wait time.Duration
	}{
		{tg.Result{Outcome: tg.Unauthorized}, time.Hour},
		{tg.Result{Outcome: tgapi.Conflict}, time.Minute},
		{tg.Result{Outcome: tg.RateLimited, RetryAfter: 42 * time.Second}, 42 * time.Second},
		{tg.Result{Outcome: tg.Offline}, 2 * time.Second},
	} {
		if got := slept(t, tc.r); got != tc.wait {
			t.Errorf("%s: waited %v, want %v", tc.r.Outcome, got, tc.wait)
		}
	}
}

// sleepRec is a clock whose Sleep records the time asked for and returns at once.
type sleepRec struct {
	*tclock.FakeClock
	asked []time.Duration
}

func (c *sleepRec) Sleep(_ context.Context, d time.Duration) error {
	c.asked = append(c.asked, d)
	return nil
}

// slept runs pause after r and gives the one time it slept.
func slept(t *testing.T, r tg.Result) time.Duration {
	t.Helper()
	clk := &sleepRec{FakeClock: tclock.New(bottest.APIDate(), nil)}
	var out bytes.Buffer
	pause(context.Background(), Deps{Clock: clk, Log: logger(clk.FakeClock, &out)}, r, 0)
	if len(clk.asked) != 1 {
		t.Fatalf("slept %v", clk.asked)
	}
	return clk.asked[0]
}

// The credential: read from the folder systemd makes; every unsafe form is refused with a code.
func TestReadCredential(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	path := filepath.Join(dir, CredentialName)
	write := func(text string, mode os.FileMode) { writeCredential(t, path, text, mode) }
	write(bottest.SecretFile("chat_ids = 4242"), 0o400)
	s, why := ReadCredential(dir, uid)
	if why != "" || s.Usable() != "" || s.ChatIDs[0] != 4242 {
		t.Fatalf("good file: %q %+v", why, s)
	}
	cases := map[string]func(){
		string(secret.ReasonMode): func() { write(bottest.SecretFile(), 0o460) },
		string(secret.ReasonBadToken): func() {
			write("token = 1:short\n", 0o400)
		},
		string(secret.ReasonNotRegular): func() {
			_ = os.Remove(path)
			other := filepath.Join(t.TempDir(), "x")
			_ = os.WriteFile(other, []byte(bottest.SecretFile()), 0o400)
			_ = os.Symlink(other, path)
		},
		string(secret.ReasonMissing): func() { _ = os.Remove(path) },
	}
	for want, set := range cases {
		set()
		if _, why := ReadCredential(dir, uid); string(why) != want {
			t.Errorf("%s: got %q", want, why)
		}
	}
	write(bottest.SecretFile(), 0o400)
	checkCredentialPlace(t, dir, uid)
}

// BOT-LIVE: systemd 259 and 262 hand the credential over as root:root 0440 (the service's user
// reads it through an ACL); the bot took only 0400 and so never started. Group read is taken in
// that form only; group read of another owner or group, and group write, stay refused.
func TestCredentialSystemdForm(t *testing.T) {
	for _, c := range []struct {
		mode, uid, gid uint32
		ok             bool
	}{{0o440, 0, 0, true}, {0o400, 373, 373, true}, {0o440, 373, 0, false}, {0o440, 0, 373, false}, {0o440, 373, 373, false}} {
		if got := credGroupOK(c.mode, c.uid, c.gid) == ""; got != c.ok {
			t.Errorf("%o %d:%d: %v", c.mode, c.uid, c.gid, got)
		}
	}
	if groupOthersAll&^credGroupRead != 0o037 {
		t.Fatal("more than group read let through")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the fixture's mode
		t.Fatal(err)
	}
	writeCredential(t, filepath.Join(dir, CredentialName), bottest.SecretFile("chat_ids = 4242"), 0o440)
	if _, why := ReadCredential(dir, uint32(os.Getuid())); os.Getgid() != 0 && why != secret.ReasonMode { // #nosec G115 -- a uid fits
		t.Errorf("0440 in a user's group: %q", why)
	}
}

// checkCredentialPlace: a good file is refused for another owner, in a group-writable folder
// and in a folder that is not a clean absolute path.
func checkCredentialPlace(t *testing.T, dir string, uid uint32) {
	t.Helper()
	if _, why := ReadCredential(dir, uid+1); why != secret.ReasonWrongOwner {
		t.Errorf("another owner: %q", why)
	}
	if err := os.Chmod(dir, 0o770); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if _, why := ReadCredential(dir, uid); why != secret.ReasonMode {
		t.Errorf("group-writable folder: %q", why)
	}
	for _, bad := range []string{"", "relative/dir", dir + "/../" + filepath.Base(dir)} {
		if _, why := ReadCredential(bad, uid); why == "" {
			t.Errorf("%q taken", bad)
		}
	}
}

// writeCredential replaces the file at path with text in the given mode.
func writeCredential(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// --set-secret: from a pipe or from a terminal with the echo off (and back on); the input is
// never printed; a bad input or a missing filter writes nothing.
func TestSetSecret(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	gid := uint32(os.Getgid()) // #nosec G115 -- a gid fits
	owner := secret.Owner{UID: uid, GID: gid}
	path := filepath.Join(privateDir(t), "bot-secret")
	ok := func() error { return nil }
	var out, errOut bytes.Buffer
	in := SecretInput{In: strings.NewReader(bottest.SecretFile("chat_ids = 4242"))}
	if code := SetSecret(in, owner, path, ok, &out, &errOut); code != 0 {
		t.Fatalf("pipe: %d %s", code, errOut.String())
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", st, err)
	}
	echo := []string{}
	term := SecretInput{In: strings.NewReader(bottest.SecretFile()), Terminal: true, EchoOff: func() (func(), error) {
		echo = append(echo, "off")
		return func() { echo = append(echo, "on") }, nil
	}}
	if code := SetSecret(term, owner, path, ok, &out, &errOut); code != 0 || strings.Join(echo, " ") != "off on" {
		t.Fatalf("terminal: %d %v", code, echo)
	}
	if code := SetSecret(SecretInput{In: strings.NewReader("x"), Terminal: true}, owner, path, ok, &out, &errOut); code != 1 {
		t.Fatal("terminal without echo control taken")
	}
	if code := SetSecret(SecretInput{In: strings.NewReader("token = 1:x\n")}, owner, path, ok, &out, &errOut); code != 1 {
		t.Fatal("bad token taken")
	}
	refused := func() error { return os.ErrPermission }
	other := filepath.Join(t.TempDir(), "s")
	if code := SetSecret(SecretInput{In: strings.NewReader(bottest.SecretFile())}, owner, other, refused, &out, &errOut); code != 1 {
		t.Fatal("written without the filter")
	}
	if _, err := os.Stat(other); err == nil {
		t.Fatal("file written without the filter")
	}
	if leak := bottest.Leak(out.String() + errOut.String()); leak != "" {
		t.Fatalf("output holds %q", leak)
	}
	if code := ClearSecret(path, ok, &out, &errOut); code != 0 {
		t.Fatal("clear")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("not removed")
	}
}

func TestLookupUID(t *testing.T) {
	pw := []byte("root:x:0:0::/:/bin/sh\nnmbd:x:372:372::/:/usr/sbin/nologin\nbad:x:z:1::/:/x\nnmbd:x:9:9::/:/x\n")
	if u, ok := LookupUID(pw, "nmbd"); !ok || u != 372 {
		t.Errorf("nmbd: %d %v", u, ok)
	}
	for _, name := range []string{"root", "bad", "none"} {
		if _, ok := LookupUID(pw, name); ok {
			t.Errorf("%s taken", name)
		}
	}
}

// forbiddenUnitLine: root, a capability, an environment, a writable path or another runtime
// folder.
func forbiddenUnitLine(k string) bool {
	for _, p := range []string{"User=root", "AmbientCapabilities=C", "CapabilityBoundingSet=C", "Environment", "ReadWritePaths"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return strings.HasPrefix(k, "RuntimeDirectory") && k != "RuntimeDirectory=nmb-bot" && k != "RuntimeDirectoryMode=0711"
}

// The unit: own user, nmbd's group, the credential, no capability, the hardening of the other
// services, started only with the secret file.
func TestUnit(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "packaging", "systemd", "nmb-bot.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{
		"ExecStart=/usr/bin/nmb-bot --daemon", "User=nmb-bot", "Group=nmb-bot", "SupplementaryGroups=nmbd",
		"LoadCredential=" + CredentialName + ":/etc/nmb/bot-secret", "ConditionPathExists=/etc/nmb/bot-secret",
		"NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=", "ProtectSystem=strict", "PrivateTmp=yes",
		"ProtectHome=yes", "PrivateDevices=yes", "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6", "RestrictSUIDSGID=yes",
		"SystemCallArchitectures=native", "SystemCallFilter=@system-service", "MemoryDenyWriteExecute=yes", "UMask=0077",
		"StateDirectory=nmb-bot", "StateDirectoryMode=0700", // S-11h: the chats' languages
		// BOXINFO: /run/nmb-bot, whose presence tells nmbd's "This box" card the bot runs (systemd
		// removes it at the stop); SMALLGAPS: it holds the log-only socket, 0711 so that nmbd can
		// reach the name but not list the folder
		"RuntimeDirectory=nmb-bot", "RuntimeDirectoryMode=0711",
	} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, k := range keys {
		if forbiddenUnitLine(k) {
			t.Errorf("unit has %q", k)
		}
	}
}
