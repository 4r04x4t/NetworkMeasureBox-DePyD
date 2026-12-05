//go:build !router

package botact

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/sysact"
)

const (
	tok = "123456789:AAEhBP0av28bQ2Y8C1z0c3QF9WLyP6n2Gjk"
	id1 = "0123456789abcdef"
	id2 = "fedcba9876543210"
	now = int64(1_800_000_000)
)

type fakeSys struct {
	loaded   bool
	active   string
	stored   bool
	chats    []int64
	staged   string
	pairOut  []string // one answer per call; the last repeats
	checkOut string
	checkErr error
	setErr   error
	verdict  string // CheckToken's answer; "" is TokenGood
	calls    []string
	setLines []string
	dropped  int
}

func (f *fakeSys) Loaded() bool   { return f.loaded }
func (f *fakeSys) Active() string { return f.active }
func (f *fakeSys) Start() error   { f.calls = append(f.calls, "start"); f.active = "active"; return nil }
func (f *fakeSys) Stop() error    { f.calls = append(f.calls, "stop"); f.active = "inactive"; return nil }
func (f *fakeSys) Restart() error {
	f.calls = append(f.calls, "restart")
	f.active = "active"
	return nil
}
func (f *fakeSys) SetSecret(b []byte) error {
	f.calls = append(f.calls, "set")
	f.setLines = append(f.setLines, string(b))
	if f.setErr == nil {
		f.stored = true
	}
	return f.setErr
}

func (f *fakeSys) Pair() ([]byte, error) {
	f.calls = append(f.calls, "pair")
	out := f.pairOut[0]
	if len(f.pairOut) > 1 {
		f.pairOut = f.pairOut[1:]
	}
	return []byte(out), nil
}

func (f *fakeSys) Check() ([]byte, error) {
	f.calls = append(f.calls, "check")
	return []byte(f.checkOut), f.checkErr
}

func (f *fakeSys) CheckToken(b []byte) string {
	f.calls = append(f.calls, "token:"+string(b))
	if f.verdict == "" {
		return TokenGood
	}
	return f.verdict
}

func (f *fakeSys) Secret() (secret.Settings, secret.Reason) {
	if !f.stored {
		return secret.Settings{}, secret.ReasonMissing
	}
	t, _ := secret.NewToken([]byte(tok))
	return secret.Settings{Token: t, ChatIDs: f.chats, Language: "de", Name: "Box", NotifySpeed: "all"}, ""
}

func (f *fakeSys) Token() ([]byte, secret.Reason) {
	defer f.DropToken()
	if f.staged == "" {
		return nil, secret.ReasonMissing
	}
	return []byte(f.staged), ""
}

func (f *fakeSys) DropToken()                 { f.staged = ""; f.dropped++ }
func (f *fakeSys) LastError() (string, int64) { return "bot_refused reason=no_chat_ids", 5 }

type memStore struct {
	last   string
	result *Result
	status *Status
}

func (m *memStore) LastID() string            { return m.last }
func (m *memStore) SetLastID(id string) error { m.last = id; return nil }
func (m *memStore) Save(r Result) error       { m.result = &r; return nil }
func (m *memStore) SaveStatus(s Status) error { m.status = &s; return nil }

func bed(f *fakeSys) (*Applier, *memStore, *int) {
	st := &memStore{}
	slept := 0
	return &Applier{Sys: f, Store: st, Now: func() int64 { return now }, Sleep: func(time.Duration) { slept++ }}, st, &slept
}

func want(t *testing.T, w Want) []byte {
	t.Helper()
	if w.ID == "" {
		w.ID = id1
	}
	if w.At == 0 {
		w.At = now
	}
	b, _ := json.Marshal(w)
	return b
}

func save(token bool) Want {
	return Want{Action: ActSave, Token: token, Language: "hu", Name: "Home box", NotifySpeed: "failed"}
}

// BOT-WEB: only the closed request form is taken.
func TestParseWantRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown action": `{"action":"shell","id":"` + id1 + `","at":1}`,
		"extra member":   `{"action":"status","id":"` + id1 + `","at":1,"unit":"sshd"}`,
		"bad id":         `{"action":"status","id":"../x","at":1}`,
		"no time":        `{"action":"status","id":"` + id1 + `"}`,
		"token on pair":  `{"action":"pair","id":"` + id1 + `","at":1,"token":true}`,
		"bad language":   `{"action":"save","id":"` + id1 + `","at":1,"language":"xx","name":"a","notify_speed":"all"}`,
		"bad name":       `{"action":"save","id":"` + id1 + `","at":1,"language":"en","name":"a\nb","notify_speed":"all"}`,
		"bad notify":     `{"action":"save","id":"` + id1 + `","at":1,"language":"en","name":"a","notify_speed":"loud"}`,
		"two objects":    `{"action":"status","id":"` + id1 + `","at":1}{}`,
		"oversized":      `{"action":"status","id":"` + id1 + `","at":1}` + strings.Repeat(" ", WantMax),
	} {
		if _, err := ParseWant([]byte(raw)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, err := ParseWant(want(t, save(true))); err != nil {
		t.Fatalf("a good save refused: %v", err)
	}
}

// BOT-WEB: a save hands the token and the plain settings to --set-secret on standard input,
// restarts a running bot, drops the token file, and publishes nothing of the token.
func TestSaveToken(t *testing.T) {
	f := &fakeSys{loaded: true, active: "active", staged: tok, chats: []int64{7}}
	a, st, _ := bed(f)
	r, done := a.Run(want(t, save(true)))
	if !done || r.Outcome != OutOK || !slices.Equal(f.calls, []string{"token:" + tok, "set", "restart"}) {
		t.Fatalf("%+v %v", r, f.calls)
	}
	if f.setLines[0] != "token = "+tok+"\nlanguage = hu\nname = Home box\nnotify_speed = failed\n" {
		t.Fatalf("lines %q", f.setLines[0])
	}
	pub, _ := json.Marshal([]any{st.result, st.status})
	if bytes.Contains(pub, []byte(tok)) || bytes.Contains(pub, []byte("AAEh")) || f.staged != "" {
		t.Fatalf("published %s, staged %q", pub, f.staged)
	}
	if !st.status.TokenSet || st.status.Chats != 1 || !st.status.Configured || st.status.LastError == "" {
		t.Fatalf("status %+v", st.status)
	}
}

// BOT-WEB: refusals of a save: a bad token, a missing token file, no token at all.
func TestSaveRefusals(t *testing.T) {
	f := &fakeSys{loaded: true, staged: "not a token"}
	a, _, _ := bed(f)
	if r, _ := a.Run(want(t, save(true))); r.Reason != ReasonBadToken || len(f.setLines) != 0 {
		t.Fatalf("bad token: %+v %v", r, f.calls)
	}
	f = &fakeSys{loaded: true}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, save(true))); r.Reason != ReasonNoToken || len(f.setLines) != 0 {
		t.Fatalf("no token file: %+v", r)
	}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, save(false))); r.Reason != ReasonNoToken || len(f.setLines) != 0 {
		t.Fatalf("nothing stored: %+v", r)
	}
	f.stored = true
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, save(false))); r.Outcome != OutOK || strings.Contains(f.setLines[0], "token") {
		t.Fatalf("settings only: %+v %q", r, f.setLines)
	}
}

// BOT-LIVE: a token of the right form that Telegram refuses (getMe 401) is not stored; one
// Telegram did not answer about is stored (the bot asks again when it starts).
func TestSaveAsksTelegram(t *testing.T) {
	f := &fakeSys{loaded: true, staged: tok, verdict: TokenRefused}
	a, st, _ := bed(f)
	if r, _ := a.Run(want(t, save(true))); r.Reason != ReasonBadToken || len(f.setLines) != 0 || f.staged != "" {
		t.Fatalf("refused token: %+v %v", r, f.calls)
	}
	if pub, _ := json.Marshal(st.result); bytes.Contains(pub, []byte("AAEh")) {
		t.Fatalf("published %s", pub)
	}
	f = &fakeSys{loaded: true, staged: tok, verdict: TokenUnknown}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, save(true))); r.Outcome != OutOK || len(f.setLines) != 1 {
		t.Fatalf("unknown: %+v %v", r, f.calls)
	}
	for out, v := range map[string]string{"token ok\n": TokenGood, "token refused\n": TokenRefused, "": TokenUnknown, "token ok\nx": TokenUnknown} {
		if got := TokenVerdict([]byte(out), nil); got != v {
			t.Errorf("%q: %s, want %s", out, got, v)
		}
	}
}

// BOT-LIVE: nmb-bot is found in /usr/local/bin when /usr/bin has none (ostree laptop); a file
// another user owns or others may write is not taken.
func TestFindProg(t *testing.T) {
	usr, local := t.TempDir(), t.TempDir()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid is never negative
	if got := findProg([]string{usr, local}, "nmb-bot", me); got != filepath.Join(usr, "nmb-bot") {
		t.Fatalf("none: %s", got)
	}
	p := filepath.Join(local, "nmb-bot")
	if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findProg([]string{usr, local}, "nmb-bot", me); got != p {
		t.Fatalf("local: %s", got)
	}
	if got := findProg([]string{usr, local}, "nmb-bot", me+1); got == p {
		t.Fatal("another owner's program taken")
	}
	_ = os.Chmod(p, 0o757)
	if got := findProg([]string{usr, local}, "nmb-bot", me); got == p {
		t.Fatal("a program others may write taken")
	}
}

// BOT-WEB: a stale request is not done, a repeated id is not done twice, and the token file
// is dropped on every path, a refused request included.
func TestStaleRepeatAndDrop(t *testing.T) {
	f := &fakeSys{loaded: true, stored: true, staged: tok}
	a, _, _ := bed(f)
	w := save(true)
	w.At = now - MaxAgeS - 1
	if r, _ := a.Run(want(t, w)); r.Outcome != OutStale || len(f.calls) != 0 || f.staged != "" {
		t.Fatalf("stale: %+v %v", r, f.calls)
	}
	f.staged = tok
	if _, done := a.Run(want(t, w)); done || f.staged != "" {
		t.Fatal("a repeated id was done, or its token kept")
	}
	f.staged = tok
	if _, done := a.Run([]byte(`{"action":"rm"}`)); done || f.staged != "" {
		t.Fatal("a refused request kept the token")
	}
}

// BOT-WEB: pairing stops the bot, takes the one private sender that is not listed and wrote
// after the request, adds it to the stored chats and starts the bot.
func TestPairAddsNewest(t *testing.T) {
	f := &fakeSys{loaded: true, active: "active", stored: true, chats: []int64{7},
		pairOut: []string{"no private message waits\n", "id 7 seen 3 s ago (listed)\nid 50 seen 90 s ago\nid 42 seen 4 s ago\nid 9\nid 42 seen 4 s ago\n"}}
	a, _, slept := bed(f)
	r, _ := a.Run(want(t, Want{Action: ActPair}))
	if r.Outcome != OutOK || r.Added != 1 || f.setLines[0] != "chat_ids = 7,42\n" || *slept != 1 {
		t.Fatalf("%+v %q slept %d", r, f.setLines, *slept)
	}
	if !slices.Equal(f.calls, []string{"stop", "pair", "pair", "set", "restart"}) {
		t.Fatalf("calls %v", f.calls)
	}
}

// BOT-WEB: no message within the tries, four chats, or no token: nothing is written.
func TestPairRefusals(t *testing.T) {
	f := &fakeSys{loaded: true, active: "active", stored: true, chats: []int64{7}, pairOut: []string{"id 7 seen 1 s ago (listed)\nid 8 seen 9999 s ago\n"}}
	a, _, _ := bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActPair})); r.Reason != ReasonNoMessage || len(f.setLines) != 0 || f.calls[len(f.calls)-1] != "start" {
		t.Fatalf("no message: %+v %v", r, f.calls)
	}
	f = &fakeSys{loaded: true, stored: true, pairOut: []string{"id 42 seen 2 s ago\nid 43 seen 3 s ago\n"}}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActPair})); r.Reason != ReasonNoMessage || len(f.setLines) != 0 {
		t.Fatalf("two new senders: %+v", r)
	}
	f = &fakeSys{loaded: true, stored: true, chats: []int64{1, 2, 3, 4}}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActPair})); r.Reason != ReasonChatsFull || len(f.calls) != 0 {
		t.Fatalf("full: %+v", r)
	}
	f = &fakeSys{loaded: true}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActPair})); r.Reason != ReasonNoToken || len(f.calls) != 0 {
		t.Fatalf("no token: %+v", r)
	}
}

// BOT-WEB: the test message and start need a chat; stop is plain.
func TestTestStartStop(t *testing.T) {
	f := &fakeSys{loaded: true, stored: true, chats: []int64{7, 8}, checkOut: "sent 1 of 2\n", checkErr: errors.New("exit 1")}
	a, _, _ := bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActTest})); r.Outcome != OutFailed || r.Sent != 1 || r.Of != 2 {
		t.Fatalf("test: %+v", r)
	}
	f = &fakeSys{loaded: true, stored: true}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActStart})); r.Reason != ReasonNoChats || len(f.calls) != 0 {
		t.Fatalf("start without chats: %+v", r)
	}
	if r, _ := a.Run(want(t, Want{Action: ActTest, ID: id2})); r.Reason != ReasonNoChats || len(f.calls) != 0 {
		t.Fatalf("test without chats: %+v", r)
	}
	f = &fakeSys{loaded: false, stored: true, chats: []int64{7}}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActStart})); r.Reason != ReasonNotInstall {
		t.Fatalf("start not installed: %+v", r)
	}
	f = &fakeSys{loaded: true, active: "active"}
	a, st, _ := bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActStop})); r.Outcome != OutOK || f.calls[0] != "stop" || st.status.Active != "inactive" {
		t.Fatalf("stop: %+v %v", r, f.calls)
	}
}

// BOT-WEB: the real Machine calls fixed programs with fixed arguments; the secret goes only on
// standard input.
func TestMachineArgv(t *testing.T) {
	var got []string
	var stdin [][]byte
	m := Machine{Dir: t.TempDir(), Exec: func(in []byte, prog string, args ...string) ([]byte, error) {
		got = append(got, prog+" "+strings.Join(args, " "))
		stdin = append(stdin, bytes.Clone(in))
		return nil, nil
	}}
	_ = m.SetSecret([]byte("token = " + tok + "\n"))
	_, _ = m.Pair()
	_, _ = m.Check()
	_ = m.CheckToken([]byte(tok))
	_ = m.Start()
	_ = m.Stop()
	bp := botProg()
	wantArgv := []string{bp + " --set-secret", bp + " --pair", bp + " --check", bp + " --check-token",
		"/usr/bin/systemctl start -- nmb-bot.service", "/usr/bin/systemctl stop -- nmb-bot.service"}
	if !slices.Equal(got, wantArgv) || !bytes.Contains(stdin[0], []byte(tok)) || string(stdin[3]) != "token = "+tok+"\n" {
		t.Fatalf("%q", got)
	}
	for _, a := range got {
		if strings.Contains(a, tok) {
			t.Fatal("the token on a command line")
		}
	}
}

// BOT-WEB: the last error is the newest warning, bot lines as codes, others cut and cleaned.
func TestLastError(t *testing.T) {
	lines := []sysact.Line{
		{TimeUS: 1, Priority: 6, Message: `{"level":"warn","event":"old"}`},
		{TimeUS: 2, Priority: 6, Message: `{"level":"warn","event":"bot_refused","values":{"reason":"no_chat_ids","a":1}}`},
		{TimeUS: 3, Priority: 6, Message: `{"level":"info","event":"bot_started"}`},
	}
	if s, ts := LastError(lines); s != "bot_refused a=1 reason=no_chat_ids" || ts != 2 {
		t.Fatalf("%q %d", s, ts)
	}
	lines = append(lines, sysact.Line{TimeUS: 4, Priority: 3, Message: "x\x1b" + strings.Repeat("y", 500)})
	if s, ts := LastError(lines); ts != 4 || len(s) > ErrorMax || strings.ContainsRune(s, 0x1b) {
		t.Fatalf("%q %d", s, ts)
	}
	if s, _ := LastError(nil); s != "" {
		t.Fatal(s)
	}
}

// BOT-WEB: the token file is read only when nmbd's and 0600, and is gone afterwards.
func TestMachineTokenFile(t *testing.T) {
	m := Machine{Dir: t.TempDir()}
	m.DropToken() // a missing file is fine
	other := t.TempDir()
	if os.WriteFile(filepath.Join(other, TokenName), nil, 0o600) != nil || os.Symlink(other, filepath.Join(m.Dir, "link")) != nil {
		t.Fatal("setup")
	}
	Machine{Dir: filepath.Join(m.Dir, "link")}.DropToken()
	if _, err := os.Stat(filepath.Join(other, TokenName)); err != nil {
		t.Fatal("a file was removed through a linked folder")
	}
	if os.WriteFile(filepath.Join(m.Dir, TokenName), nil, 0o600) != nil {
		t.Fatal("setup")
	}
	m.DropToken()
	if _, err := os.Stat(filepath.Join(m.Dir, TokenName)); !os.IsNotExist(err) {
		t.Fatal("the token file was kept")
	}
	if _, why := m.Token(); why == "" {
		t.Fatal("a missing file was read")
	}
}

func FuzzNewChat(f *testing.F) {
	f.Add([]byte("id 42 seen 4 s ago\nid 7 seen 1 s ago (listed)\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		id, ok := NewChat(b, []int64{7}, 60)
		if ok && (id <= 0 || id == 7 || id > 1<<53-1) {
			t.Fatalf("taken %d", id)
		}
		n, m := ParseSent(b)
		if n < 0 || n > m || m > MaxChats {
			t.Fatalf("%d of %d", n, m)
		}
	})
}

func FuzzParseWant(f *testing.F) {
	f.Add([]byte(`{"action":"save","id":"0123456789abcdef","at":1,"language":"en","name":"a","notify_speed":"all"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err == nil && (!slices.Contains(Actions(), w.Action) || !IDOK(w.ID)) {
			t.Fatalf("%+v", w)
		}
	})
}
