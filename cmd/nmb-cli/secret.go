//go:build !router

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// maxSecretLine bounds the menu's password line (the web's password is at most 128 bytes).
const maxSecretLine = 256

// exitInterrupted is the shell's code for a program ended by SIGINT (128 + 2).
const exitInterrupted = 130

// errInterrupted is returned when a signal ends the prompt and the exit hook did not end the process.
var errInterrupted = errors.New("interrupted")

// terminal reads and sets the echo state of one terminal.
type terminal interface {
	get() (*unix.Termios, error)
	set(*unix.Termios) error
}

// fdTerminal is the terminal on a file descriptor.
type fdTerminal int

func (t fdTerminal) get() (*unix.Termios, error) { return unix.IoctlGetTermios(int(t), unix.TCGETS) }
func (t fdTerminal) set(s *unix.Termios) error   { return unix.IoctlSetTermios(int(t), unix.TCSETS, s) }

// secretPrompt is one password prompt: the terminal, its input and output, the signals that end
// it, and the exit hook.
type secretPrompt struct {
	term terminal
	in   io.Reader
	out  io.Writer
	sigs <-chan os.Signal
	exit func(int)
}

// readSecret reads one line from the terminal on standard input with echo off, and turns echo
// back on before it returns, also on end of input and when Ctrl-C, SIGTERM or SIGHUP ends the
// prompt (the menu's web password).
func readSecret(prompt string) (string, error) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	fd := fdTerminal(os.Stdin.Fd()) // #nosec G115 -- a file descriptor fits an int
	return secretPrompt{term: fd, in: os.Stdin, out: os.Stderr, sigs: sigs, exit: os.Exit}.read(prompt)
}

type lineResult struct {
	line string
	err  error
}

// read turns echo off, reads one line or waits for a signal, and restores the old state first.
func (p secretPrompt) read(prompt string) (string, error) {
	old, err := p.term.get()
	if err != nil {
		return "", errors.New("standard input is not a terminal")
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if err := p.term.set(&quiet); err != nil {
		return "", errors.New("echo cannot be turned off")
	}
	_, _ = fmt.Fprint(p.out, prompt)
	done := make(chan lineResult, 1)
	go func() {
		line, err := bufio.NewReaderSize(p.in, maxSecretLine).ReadString('\n')
		done <- lineResult{line, err}
	}()
	select {
	case r := <-done:
		p.restore(old)
		if r.err != nil {
			return "", errors.New("the password cannot be read")
		}
		return strings.TrimRight(r.line, "\r\n"), nil
	case <-p.sigs:
		p.restore(old)
		p.exit(exitInterrupted)
		return "", errInterrupted
	}
}

// restore puts the terminal's old state back and ends the prompt's line.
func (p secretPrompt) restore(old *unix.Termios) {
	_ = p.term.set(old)
	_, _ = fmt.Fprintln(p.out)
}
