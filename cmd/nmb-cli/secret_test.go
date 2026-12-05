//go:build !router

package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeTerm records the terminal's echo state.
type fakeTerm struct{ state unix.Termios }

func (f *fakeTerm) get() (*unix.Termios, error) { s := f.state; return &s, nil }
func (f *fakeTerm) set(s *unix.Termios) error   { f.state = *s; return nil }

func newPrompt(in io.Reader, sigs chan os.Signal, exit func(int)) (secretPrompt, *fakeTerm) {
	ft := &fakeTerm{state: unix.Termios{Lflag: unix.ECHO | unix.ICANON}}
	return secretPrompt{term: ft, in: in, out: &bytes.Buffer{}, sigs: sigs, exit: exit}, ft
}

// Echo is back on after a line, after end of input and after Ctrl-C at the prompt.
func TestSecretRestoresEcho(t *testing.T) {
	p, ft := newPrompt(strings.NewReader("pw\n"), make(chan os.Signal), nil)
	if s, err := p.read("> "); err != nil || s != "pw" || ft.state.Lflag&unix.ECHO == 0 {
		t.Fatalf("line: %q %v echo=%v", s, err, ft.state.Lflag&unix.ECHO != 0)
	}
	p, ft = newPrompt(strings.NewReader(""), make(chan os.Signal), nil)
	if _, err := p.read("> "); err == nil || ft.state.Lflag&unix.ECHO == 0 {
		t.Fatalf("EOF: %v echo=%v", err, ft.state.Lflag&unix.ECHO != 0)
	}
	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	sigs := make(chan os.Signal, 1)
	code := -1
	var echoAtExit bool
	p, ft = newPrompt(r, sigs, nil)
	p.exit = func(c int) { code = c; echoAtExit = ft.state.Lflag&unix.ECHO != 0 }
	sigs <- syscall.SIGINT
	if _, err := p.read("> "); err != errInterrupted || code != exitInterrupted || !echoAtExit {
		t.Fatalf("Ctrl-C: %v code=%d echo at exit=%v", err, code, echoAtExit)
	}
}
