//go:build !router

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// maxSecretLine bounds the menu's password line (the web's password is at most 128 bytes).
const maxSecretLine = 256

// readSecret reads one line from the terminal on standard input with echo off, and turns echo
// back on before it returns (the menu's web password).
func readSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd()) // #nosec G115 -- a file descriptor fits an int
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", errors.New("standard input is not a terminal")
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return "", errors.New("echo cannot be turned off")
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, old)
		_, _ = fmt.Fprintln(os.Stderr)
	}()
	_, _ = fmt.Fprint(os.Stderr, prompt)
	line, err := bufio.NewReaderSize(os.Stdin, maxSecretLine).ReadString('\n')
	if err != nil {
		return "", errors.New("the password cannot be read")
	}
	return strings.TrimRight(line, "\r\n"), nil
}
