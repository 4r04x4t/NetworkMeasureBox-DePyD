package main

import (
	"bytes"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tlsdial"
	"nmb/internal/testbed/host"
)

// TestMain gives the test binary its own HOME, TMPDIR and GOTMPDIR and fails it when a test
// leaves anything there.
func TestMain(m *testing.M) { host.Main(m) }

const (
	referenceFile = "../../docs/cli/nmb-bot.md"
	helpBegin     = "<!-- nmb-bot-help" + helpProfile + "-begin -->\n```text\n"
	helpEnd       = "```\n<!-- nmb-bot-help" + helpProfile + "-end -->"
)

func fakeInfo() (*debug.BuildInfo, bool) {
	return &debug.BuildInfo{
		GoVersion: "go1.27.4",
		Main:      debug.Module{Path: "nmb", Version: "v0.0.0-20261111000000-000000000000"},
		Settings:  []debug.BuildSetting{{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "mips"}},
	}, true
}

// recorder is a system whose modes note that they were called.
type recorder struct{ calls []string }

func (r *recorder) system() system {
	mode := func(name string, code int) command {
		return func(io.Writer, io.Writer) int {
			r.calls = append(r.calls, name)
			return code
		}
	}
	return system{build: fakeInfo, daemon: mode("daemon", 31), setSecret: mode("set-secret", 32), clearSecret: mode("clear-secret", 33),
		pair: mode("pair", 34), check: mode("check", 35), checkToken: mode("check-token", 36), pairCode: mode("pair-code", 37)}
}

func call(r *recorder, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = entry(r.system(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// Brief 5.2: each option, alone on the line, runs its mode once and its code is the exit code.
func TestEachOptionRunsItsMode(t *testing.T) {
	for option, want := range map[string]struct {
		mode string
		code int
	}{"--daemon": {"daemon", 31}, "--set-secret": {"set-secret", 32}, "--clear-secret": {"clear-secret", 33}, "--pair": {"pair", 34}, "--check": {"check", 35}, "--check-token": {"check-token", 36}, "--pair-code": {"pair-code", 37}} {
		r := &recorder{}
		code, out, errOut := call(r, option)
		if code != want.code || strings.Join(r.calls, " ") != want.mode || out != "" || errOut != "" {
			t.Errorf("%s: exit %d, modes %v, output %q %q", option, code, r.calls, out, errOut)
		}
	}
	r := &recorder{}
	for _, option := range []string{"--help", "-h", "-help"} {
		if code, out, errOut := call(r, option); code != exitOK || out != usage || errOut != "" {
			t.Errorf("%s: exit %d, %q", option, code, errOut)
		}
	}
	if code, out, _ := call(r, "--version"); code != exitOK || !strings.HasPrefix(out, "version: v0.0.0-20261111000000-000000000000\nmodule: nmb\n") {
		t.Errorf("--version: exit %d, %q", code, out)
	}
	if len(r.calls) != 0 {
		t.Errorf("--help or --version ran a mode: %v", r.calls)
	}
	var out, errOut bytes.Buffer
	sys := r.system()
	sys.build = func() (*debug.BuildInfo, bool) { return nil, false }
	if code := entry(sys, []string{"--version"}, &out, &errOut); code != exitFailure || out.Len() != 0 {
		t.Errorf("--version without build information: exit %d", code)
	}
}

// B-R03, attack test 2 (TestSecretArgvAndEnvRefused): a token as an argument in any form, the
// option --token, and the variable NMB_TELEGRAM_TOKEN: a usage error or no effect at all; no
// mode runs with it, nothing is stored (the mode that stores is not called), and no byte of
// the value is printed.
func TestSecretArgvAndEnvRefused(t *testing.T) {
	tok := bottest.Token()
	uses := [][]string{
		{"--set-secret", tok},
		{"--set-secret=" + tok},
		{"--set-secret", "token = " + tok},
		{"--token", tok},
		{"--token=" + tok},
		{"-token", tok},
		{tok},
		{"--daemon", "--token", tok},
		{"--daemon", tok},
		{"--check", "--token=" + tok},
		{"--pair", tok},
		{"--daemon", "--check"},
		{"--daemon", "--daemon"},
		{},
		{""},
		{"--Daemon"},
		{"daemon"},
		{"--status"},
		{"--json"},
	}
	for _, args := range uses {
		r := &recorder{}
		code, out, errOut := call(r, args...)
		if code != exitUsage || len(r.calls) != 0 || out != "" {
			t.Errorf("%d arguments: exit %d, modes %v, stdout %q", len(args), code, r.calls, out)
		}
		if bottest.Leak(errOut) != "" || !strings.HasSuffix(errOut, usage) || !strings.HasPrefix(errOut, "nmb-bot: exactly one option") {
			t.Errorf("%d arguments: stderr %q", len(args), strings.ReplaceAll(errOut, tok, "<token>"))
		}
	}
	// the environment: the program reads none, so the variable changes nothing
	for _, name := range []string{"NMB_TELEGRAM_TOKEN", "TELEGRAM_TOKEN", "NMB_BOT_TOKEN"} {
		t.Setenv(name, tok)
	}
	r := &recorder{}
	if code, out, errOut := call(r, "--daemon"); code != 31 || strings.Join(r.calls, " ") != "daemon" || bottest.Leak(out+errOut) != "" {
		t.Errorf("with the variable set: exit %d, modes %v", code, r.calls)
	}
	if code, out, errOut := call(r, "--help"); code != exitOK || bottest.Leak(out+errOut) != "" {
		t.Errorf("--help with the variable set: exit %d", code)
	}
}

// The command reference holds exactly the --help output.
func TestHelpMatchesReference(t *testing.T) {
	doc, err := os.ReadFile(referenceFile)
	if err != nil {
		t.Fatalf("reading the reference: %v", err)
	}
	text := string(doc)
	begin, end := strings.Index(text, helpBegin), strings.Index(text, helpEnd)
	if begin < 0 || end < begin {
		t.Fatalf("%s has no usage block between the markers", referenceFile)
	}
	if block := text[begin+len(helpBegin) : end]; block != usage {
		t.Errorf("reference block differs from --help:\nreference:\n%s\n--help:\n%s", block, usage)
	}
	for _, line := range strings.Split(usage, "\n") {
		if len(line) > 79 {
			t.Errorf("a usage line of %d columns: %q", len(line), line)
		}
	}
}

// The client's Host header and the dialled, verified name are one name.
func TestOneHostName(t *testing.T) {
	if tg.Host != tlsdial.Host || tlsdial.Port != "443" {
		t.Errorf("the client names %q, the dial %q port %s", tg.Host, tlsdial.Host, tlsdial.Port)
	}
}

// B-R14 (TestNoListener): the bot never listens: no source of it names a listen or an accept.
// B-R03: none reads the environment or the arguments beyond main's one use; none starts a
// program.
func TestNoListener(t *testing.T) {
	refused := []string{"net.Listen", "ListenTCP", "ListenUDP", "ListenUnix", "ListenPacket", "ListenConfig", ".Accept(",
		"os.Getenv", "os.LookupEnv", "os.Environ", "syscall.Getenv", "os/exec", "os.StartProcess", "syscall.Exec", "syscall.ForkExec"}
	files, args := 0, 0
	for _, root := range []string{".", "../../internal/bot"} {
		sources, err := bottest.ProductSources(root)
		if err != nil {
			t.Fatal(err)
		}
		for path, text := range sources {
			files++
			args += strings.Count(text, "os.Args")
			if found := namesIn(text, refused); len(found) != 0 {
				t.Errorf("%s names %v", path, found)
			}
		}
	}
	bottest.Equal(t, "uses of os.Args (once, in main)", args, 1)
	if files < 20 {
		t.Errorf("only %d sources were read", files)
	}
}

// namesIn are the names text holds.
func namesIn(text string, names []string) []string {
	var found []string
	for _, n := range names {
		if strings.Contains(text, n) {
			found = append(found, n)
		}
	}
	return found
}
