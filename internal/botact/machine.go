//go:build !router

package botact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"nmb/internal/clock"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"nmb/internal/bot/secret"
	"nmb/internal/sysact"
)

// The machine's fixed places and programs.
const (
	WantDir    = "/var/lib/nmbd/botact" // nmbd's request folder (0700, nmbd's)
	WantName   = "want"
	TokenName  = "token"
	StateDir   = "/var/lib/nmb-botact" // the helper's StateDirectory (0755): results 0644
	secretPath = "/etc/nmb/bot-secret" // #nosec G101 -- the secret file's path, not the secret
	botName    = "nmb-bot"
	systemctl  = "/usr/bin/systemctl"
	journalctl = "/usr/bin/journalctl"
	passwdFile = "/etc/passwd"
	nmbdUser   = "nmbd"
	readMax    = 64 << 10
	outMax     = 1 << 20
	runTimeout = 60 * time.Second
	// journalLines: how far back the last warning of the bot is looked for.
	journalLines = 200
)

// Machine is the real System: fixed programs, arguments as lists, no shell, a fixed
// environment, the secret only on a program's standard input.
type Machine struct {
	// Exec runs one program with its arguments and standard input; nil is the real one. Tests
	// record the calls through it.
	Exec func(stdin []byte, prog string, args ...string) ([]byte, error)
	// Dir is nmbd's request folder; "" is WantDir.
	Dir string
	// Clock bounds each real program run.
	Clock clock.Clock
}

func (m Machine) exec(stdin []byte, prog string, args ...string) ([]byte, error) {
	if m.Exec != nil {
		return m.Exec(stdin, prog, args...)
	}
	return m.run(stdin, prog, args...)
}

func (m Machine) run(stdin []byte, prog string, args ...string) ([]byte, error) {
	ctx, cancel := m.Clock.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs, fixed arguments
	cmd.Env, cmd.Dir = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}, "/"
	cmd.Stdin = bytes.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: outMax}
	err := cmd.Run()
	return out.Bytes(), err
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	k := min(len(p), l.n)
	l.n -= k
	_, _ = l.w.Write(p[:k])
	return len(p), nil
}

func (m Machine) dir() string {
	if m.Dir == "" {
		return WantDir
	}
	return m.Dir
}

// Loaded reports a unit systemd knows.
func (m Machine) Loaded() bool { return m.show("LoadState") == "loaded" }

// Active is systemd's ActiveState word of the bot's unit.
func (m Machine) Active() string { return m.show("ActiveState") }

func (m Machine) show(prop string) string {
	b, _ := m.exec(nil, systemctl, "show", "-p", prop, "--value", "--", unit)
	return clean(strings.TrimSpace(string(b)), 32)
}

// Start starts nmb-bot.service (and nothing else).
func (m Machine) Start() error { return m.ctl("start") }

// Stop stops nmb-bot.service (and nothing else).
func (m Machine) Stop() error { return m.ctl("stop") }

// Restart restarts nmb-bot.service (and nothing else).
func (m Machine) Restart() error { return m.ctl("restart") }

func (m Machine) ctl(verb string) error {
	_, err := m.exec(nil, systemctl, verb, "--", unit)
	return err
}

// SetSecret hands the lines to nmb-bot --set-secret on its standard input.
func (m Machine) SetSecret(lines []byte) error {
	_, err := m.exec(lines, botProg(), "--set-secret")
	return err
}

// Pair runs nmb-bot --pair-code with the code on its standard input.
func (m Machine) Pair(code string) ([]byte, error) {
	return m.exec([]byte("code = "+code+"\n"), botProg(), "--pair-code")
}

// Check runs nmb-bot --check; its exit code fails when a chat did not take the message.
func (m Machine) Check() ([]byte, error) { return m.exec(nil, botProg(), "--check") }

// CheckToken asks Telegram (getMe) about the token, given to nmb-bot --check-token on its
// standard input: TokenGood, TokenRefused (401/404) or TokenUnknown (no answer).
func (m Machine) CheckToken(tok []byte) string {
	in := append([]byte("token = "), tok...)
	in = append(in, '\n')
	defer clear(in)
	out, err := m.exec(in, botProg(), "--check-token")
	return TokenVerdict(out, err)
}

// botProg is nmb-bot in the first of the fixed program folders that holds it as root's, not
// writable by group or others (/usr/local/bin on a system whose /usr is read-only, ostree).
func botProg() string { return findProg([]string{"/usr/bin", "/usr/local/bin"}, botName, 0) }

// findProg is the first dir/name that is a regular file owned by uid with no group or other
// write bit; without one, the first folder's (the run then fails and says so).
func findProg(dirs []string, name string, uid uint32) string {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		var st syscall.Stat_t
		if syscall.Stat(p, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFREG && st.Uid == uid && st.Mode&0o022 == 0 {
			return p
		}
	}
	return filepath.Join(dirs[0], name)
}

// Secret reads root's secret file with the bot's own checks.
func (Machine) Secret() (secret.Settings, secret.Reason) {
	return secret.Read(secretPath, secret.Owner{})
}

// Token reads the token file nmbd staged, owned by nmbd with no group or other bit in a folder
// of nmbd's, and deletes it.
func (m Machine) Token() ([]byte, secret.Reason) {
	uid, ok := nmbdUID()
	if !ok {
		m.DropToken()
		return nil, secret.ReasonWrongOwner
	}
	b, why := secret.ReadBytes(filepath.Join(m.dir(), TokenName), secret.Owner{UID: uid}, TokenMax, 0o077)
	m.DropToken()
	return bytes.TrimSpace(b), why
}

// DropToken deletes the token file; a missing one is fine. The folder is opened without
// following a link (nmbd owns its parent's entries), and the file is unlinked inside it.
func (m Machine) DropToken() {
	dfd, err := syscall.Open(m.dir(), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	defer func() { _ = syscall.Close(dfd) }()
	_ = unix.Unlinkat(dfd, TokenName, 0)
}

func nmbdUID() (uint32, bool) {
	b, err := readBounded(passwdFile, readMax)
	if err != nil {
		return 0, false
	}
	for uid, name := range sysact.ParsePasswd(b) {
		if name == nmbdUser && uid > 0 {
			return uint32(uid), true // #nosec G115 -- a passwd uid fits 32 bits
		}
	}
	return 0, false
}

// LastError is the newest warning or error of the bot's journal.
func (m Machine) LastError() (string, int64) {
	b, err := m.exec(nil, journalctl, "--no-pager", "-q", "-o", "json", "--output-fields=MESSAGE,PRIORITY", "-n", "200", "-u", unit)
	if err != nil {
		return "", 0
	}
	return LastError(sysact.ParseJournal(b, journalLines))
}

// LastError picks the newest line of priority warning or worse, or a bot line of level warn or
// error, as "<event> <key>=<code> ...", at most ErrorMax bytes of printable text.
func LastError(lines []sysact.Line) (string, int64) {
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if text, ok := botWarning(l.Message); ok {
			return text, l.TimeUS
		}
		if l.Priority <= 4 && !strings.HasPrefix(l.Message, "{") {
			return clean(l.Message, ErrorMax), l.TimeUS
		}
	}
	return "", 0
}

func botWarning(msg string) (string, bool) {
	var v struct {
		Level  string                     `json:"level"`
		Event  string                     `json:"event"`
		Values map[string]json.RawMessage `json:"values"`
	}
	if json.Unmarshal([]byte(msg), &v) != nil || (v.Level != "warn" && v.Level != "error") {
		return "", false
	}
	keys := slices.Sorted(maps.Keys(v.Values))
	parts := []string{v.Event}
	for _, k := range keys {
		parts = append(parts, k+"="+strings.Trim(string(v.Values[k]), `"`))
	}
	return clean(strings.Join(parts, " "), ErrorMax), true
}

func clean(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= n {
			break
		}
		if !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

func readBounded(p string, max int) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed places
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, errors.New("botact: file too large")
	}
	return b, nil
}

// ReadWant reads nmbd's request (nil when there is none).
func ReadWant() []byte {
	b, err := readBounded(filepath.Join(WantDir, WantName), WantMax+1)
	if err != nil {
		return nil
	}
	return b
}
