//go:build !router

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"nmb/internal/collector/auth"
	"nmb/internal/collector/settings"
)

var errMismatch = errors.New("the two entries differ")

// runSetPassword sets the owner's page password (brief S-13 9.4). It takes no option: a
// password on the command line would land in the shell history and the process list, so a
// reference command line that passes one gets the usage text. From a terminal it asks twice
// without echo; from a pipe it reads one line.
func runSetPassword(e env, args []string) int {
	if len(args) != 0 {
		return usage(e.stderr)
	}
	if err := checkAdmin(e.data); err != nil {
		return fail(e, "%v", err)
	}
	pw, err := readNewPassword(e)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer clear(pw)
	if err := auth.CheckNew(pw); err != nil {
		return fail(e, "%v", err)
	}
	hash, err := auth.NewHash(pw, rand.Reader)
	if err != nil {
		return fail(e, "%v", err)
	}
	if err := settings.Update(e.data, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithPassword(hash), nil }); err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "password set; the running server takes it within a second")
	return exitOK
}

func readNewPassword(e env) ([]byte, error) {
	f, ok := e.stdin.(*os.File)
	if !ok || !isTerminal(int(f.Fd())) {
		return readLine(bufio.NewReader(e.stdin))
	}
	restore, err := echoOff(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	defer restore()
	r := bufio.NewReader(f)
	_, _ = fmt.Fprint(e.stderr, "New password: ")
	first, err := readLine(r)
	if err != nil {
		return nil, err
	}
	_, _ = fmt.Fprint(e.stderr, "\nAgain: ")
	second, err := readLine(r)
	_, _ = fmt.Fprintln(e.stderr)
	defer clear(second)
	if err != nil || !bytes.Equal(first, second) {
		clear(first)
		return nil, errors.Join(err, errMismatch)
	}
	return first, nil
}

// readLine reads one line; past MaxPassword+1 bytes it stops (CheckNew then refuses the length).
func readLine(r *bufio.Reader) ([]byte, error) {
	buf := make([]byte, 0, auth.MaxPassword+2)
	for len(buf) <= auth.MaxPassword {
		c, err := r.ReadByte()
		if err == io.EOF || c == '\n' && err == nil {
			break
		}
		if err != nil {
			clear(buf)
			return nil, errors.New("the password could not be read")
		}
		buf = append(buf, c)
	}
	return bytes.TrimSuffix(buf, []byte("\r")), nil
}

func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	return err == nil
}

func echoOff(fd int) (func(), error) {
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }, nil
}
