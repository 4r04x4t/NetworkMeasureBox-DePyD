//go:build !router

package termcolor

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const shippedScheme = "../../../addons/cli/pastel-pink-blue.json"

func shipped(t *testing.T) []byte {
	b, err := os.ReadFile(shippedScheme)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The shipped pastel pink and baby blue scheme passes, under its own id.
func TestShippedSchemesPass(t *testing.T) {
	files, _ := filepath.Glob("../../../addons/cli/*.json")
	if len(files) == 0 {
		t.Fatal("no shipped scheme")
	}
	for _, f := range files {
		b, _ := os.ReadFile(f) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		s, err := ParseScheme(b)
		if err != nil || filepath.Base(f) != s.ID+".json" || len(s.Variants) != 3 {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestSchemeRefusals(t *testing.T) {
	good := string(shipped(t))
	for name, c := range map[string]struct {
		file string
		want error
	}{
		"too large":         {good + strings.Repeat(" ", MaxSchemeBytes), ErrSchemeSize},
		"unknown member":    {strings.Replace(good, `"licence"`, `"script": "x", "licence"`, 1), ErrSchemeSyntax},
		"trailing data":     {good + "{}", ErrSchemeSyntax},
		"not json":          {"<x>", ErrSchemeSyntax},
		"other format":      {strings.Replace(good, "nmb-cli-colors/1", "nmb-cli-colors/2", 1), ErrSchemeValue},
		"bad id":            {strings.Replace(good, `"id": "pastel-pink-blue"`, `"id": "../x"`, 1), ErrSchemeValue},
		"url as colour":     {strings.Replace(good, `"#89cff0"`, `"url(http://x)"`, 1), ErrSchemeValue},
		"256 out of range":  {strings.Replace(good, `"fg256": 117`, `"fg256": 300`, 1), ErrSchemeValue},
		"16 out of range":   {strings.Replace(good, `"fg16": 14`, `"fg16": 16`, 1), ErrSchemeValue},
		"half a colour":     {strings.Replace(good, `"fg256": 16,`, ``, 1), ErrSchemeValue},
		"unknown role":      {strings.Replace(good, `"muted"`, `"value"`, 1), ErrSchemeValue},
		"unknown variant":   {strings.Replace(good, `"any"`, `"blue"`, 1), ErrSchemeValue},
		"escape in name":    {strings.Replace(good, `"Pastel pink`, `"\u001b[31m`, 1), ErrSchemeValue},
		"unknown licence":   {strings.Replace(good, `"MIT"`, `"WTFPL"`, 1), ErrSchemeValue},
		"no variants":       {`{"format":"nmb-cli-colors/1","id":"a","name":"a","version":"1.0.0","licence":"MIT","variants":{}}`, ErrSchemeValue},
		"escape as a value": {strings.Replace(good, `"bold": true`, `"bold": "\u001b"`, 1), ErrSchemeSyntax},
	} {
		if _, err := ParseScheme([]byte(c.file)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// fakeEnv is a terminal with the shipped scheme in a fake root.
func fakeEnv(t *testing.T, env map[string]string, terminal bool) Env {
	b := shipped(t)
	return Env{Getenv: func(k string) string { return env[k] }, Terminal: func(io.Writer) bool { return terminal }, Root: "/lib/addons",
		ReadScheme: func(p string) ([]byte, error) {
			if p == "/lib/addons/cli/pastel-pink-blue.json" {
				return b, nil
			}
			return nil, os.ErrNotExist
		}}
}

func TestDecide(t *testing.T) {
	on := map[string]string{EnvScheme: "pastel-pink-blue", EnvTerm: "xterm-256color"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range on {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, c := range map[string]struct {
		env      map[string]string
		terminal bool
		plain    bool
		note     bool
	}{
		"scheme on a terminal":     {on, true, false, false},
		"no scheme is the default": {with(EnvScheme, ""), true, true, false},
		"NO_COLOR wins":            {with(EnvNoColor, "1"), true, true, false},
		"not a terminal":           {on, false, true, false},
		"TERM dumb":                {with(EnvTerm, "dumb"), true, true, false},
		"TERM unset":               {with(EnvTerm, ""), true, true, false},
		"missing scheme":           {with(EnvScheme, "navy"), true, true, true},
		"id with a path":           {with(EnvScheme, "../../etc/x"), true, true, true},
		"light variant":            {with(EnvBG, "light"), true, false, false},
		"unknown variant is any":   {with(EnvBG, "blue"), true, false, false},
	} {
		var errOut bytes.Buffer
		p := Decide(fakeEnv(t, c.env, c.terminal), io.Discard, &errOut)
		if p.Plain() != c.plain || (errOut.String() == NoteUnused) != c.note {
			t.Errorf("%s: plain %v, note %q", name, p.Plain(), errOut.String())
		}
	}
}

func TestPaintDepths(t *testing.T) {
	env := map[string]string{EnvScheme: "pastel-pink-blue", EnvTerm: "xterm", EnvBG: "dark"}
	p := Decide(fakeEnv(t, env, true), io.Discard, io.Discard)
	if got := p.Paint("title", "T"); got != "\x1b[30;46mT\x1b[0m" {
		t.Errorf("16: %q (no bold with a colour at 16)", got)
	}
	if got := p.Paint("accent", "A"); got != "A" {
		t.Errorf("16 without a value must be plain: %q", got)
	}
	env[EnvTerm] = "xterm-256color"
	p = Decide(fakeEnv(t, env, true), io.Discard, io.Discard)
	if got := p.Paint("fail", "F"); got != "\x1b[1;4;38;5;16;48;5;218mF\x1b[0m" {
		t.Errorf("256: %q", got)
	}
	env["COLORTERM"] = "truecolor"
	p = Decide(fakeEnv(t, env, true), io.Discard, io.Discard)
	if got := p.Paint("info", "I"); got != "\x1b[38;2;137;207;240mI\x1b[0m" {
		t.Errorf("24: %q", got)
	}
	if got := p.Paint("value", "V"); got != "V" {
		t.Errorf("value is never coloured: %q", got)
	}
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

// The text is complete without the colour; a plain painter changes no byte.
func TestStatusOutSameText(t *testing.T) {
	text := "daemon: degraded\nerrors: 2 probe_timeout\nage_ms: 120\nfree text without a key\n"
	var plain, painted bytes.Buffer
	_, _ = StatusOut{To: &plain}.Write([]byte(text))
	env := map[string]string{EnvScheme: "pastel-pink-blue", EnvTerm: "xterm-256color"}
	p := Decide(fakeEnv(t, env, true), io.Discard, io.Discard)
	n, err := StatusOut{To: &painted, P: p}.Write([]byte(text))
	if plain.String() != text || err != nil || n != len(text) {
		t.Fatalf("plain changed: %q", plain.String())
	}
	if sgr.ReplaceAllString(painted.String(), "") != text || !strings.Contains(painted.String(), "\x1b[38;5;16;48;5;218mdegraded") ||
		strings.Count(painted.String(), "\x1b") == 0 || strings.Contains(sgr.ReplaceAllString(painted.String(), ""), "\x1b") {
		t.Fatalf("painted: %q", painted.String())
	}
}

func TestTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	if IsTerminal(w) || IsTerminal(&bytes.Buffer{}) {
		t.Fatal("a pipe or a buffer is no terminal")
	}
	if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		defer func() { _ = null.Close() }()
		if IsTerminal(null) {
			t.Fatal("/dev/null is no terminal")
		}
	}
	for rdev, want := range map[uint64]bool{0x8800: true, 0x0400: true, 0x0500: true, 0x0103: false, 0x8f00: true, 0x9000: false} {
		if terminalMajor(rdev) != want {
			t.Errorf("rdev %#x", rdev)
		}
	}
}

func FuzzParseScheme(f *testing.F) {
	f.Add([]byte(`{"format":"nmb-cli-colors/1"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := ParseScheme(b)
		if err != nil {
			return
		}
		p := Painter{depth: Depth256, roles: s.Variants["any"]}
		for _, r := range Roles() {
			if out := p.Paint(r, "x"); strings.Count(sgr.ReplaceAllString(out, ""), "\x1b") != 0 {
				t.Fatalf("sequence outside SGR: %q", out)
			}
		}
	})
}
