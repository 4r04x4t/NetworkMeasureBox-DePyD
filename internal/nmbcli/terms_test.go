//go:build !router

package nmbcli

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// nmb-cli terms (owner, 2026-12-05): root only, accept only on a terminal, no --yes, a known
// engine only; the rest goes to the daemon's terms body with the operation and the engine.
func TestTermsRoutesAndRefusals(t *testing.T) {
	try := func(root, tty bool, line string) (int, string, string) {
		var out, errb bytes.Buffer
		got := ""
		d := Deps{Root: root, StdinTerminal: tty, Stdin: strings.NewReader("yes\n"), Stdout: &out, Stderr: &errb,
			Socket: Socket{Terms: func(op, e string, _ io.Reader, _, _ io.Writer) int { got = op + " " + e; return 0 }}}
		return Main(d, strings.Fields(line)), got, errb.String()
	}
	for line, want := range map[string]string{"terms list": "list ", "terms show rtr": "show rtr",
		"terms accept ookla": "accept ookla", "terms withdraw ooni": "withdraw ooni"} {
		if code, got, e := try(true, true, line); code != 0 || got != want {
			t.Errorf("%s: %d %q %s", line, code, got, e)
		}
	}
	refused := []struct {
		root, tty  bool
		line, says string
	}{
		{false, true, "terms accept ookla", "root only"},
		{false, true, "terms withdraw rtr", "root only"},
		{true, false, "terms accept rtr", "needs a terminal"},
		{true, true, "terms accept speedof", "unknown engine"},
		{true, true, "terms accept ookla --yes", "--yes"},
	}
	for _, c := range refused {
		code, got, e := try(c.root, c.tty, c.line)
		if code == 0 || got != "" || !strings.Contains(e, c.says) {
			t.Errorf("%s: %d %q %q", c.line, code, got, e)
		}
	}
}
