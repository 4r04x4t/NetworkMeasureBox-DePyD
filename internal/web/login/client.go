package login

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// The client side of nmbd --web-password and --web-password-clear (brief S-01r 4.1): run by
// the owner as root over ssh. The password comes from standard input only, never from an
// argument or the environment, and is never echoed: a terminal on standard input is refused
// (the router's seccomp filter does not allow the ioctl that would turn its echo off), so the
// owner pipes it, for example
//
//	read -rs P && printf '%s\n' "$P" | nmbd --web-password; unset P
//
// (read and printf are built into the shell, so the password is in no process's arguments).
// Root is not asked of the kernel (the router's filter refuses geteuid): a user that is not root
// cannot give the file to root and the group nmb, and that refusal is the not_root answer.

// Reasons the client refuses; codes only.
const (
	ClientNotRoot     = "not_root"
	ClientTerminal    = "stdin_is_terminal"
	ClientLength      = "password_length"
	ClientBadByte     = "password_bad_byte"
	ClientRead        = "stdin_read_failed"
	ClientHashFailed  = "hash_failed"
	ClientWriteFailed = "write_failed"
)

// ClientDeps is what the client uses.
type ClientDeps struct {
	In       io.Reader
	Terminal bool // standard input is a terminal (a character device)
	Path     string
	Owner    Owner
	Random   func([]byte) error
	// Iter is the iteration count (0: Iterations).
	Iter int
}

// Set reads the password and replaces the login file; it returns "" or a refusal code.
func Set(d ClientDeps) string {
	if d.Terminal {
		return ClientTerminal
	}
	pw, reason := ReadPassword(d.In)
	if reason != "" {
		return reason
	}
	defer clear(pw)
	iter := d.Iter
	if iter == 0 {
		iter = Iterations
	}
	h, err := NewHash(pw, iter, d.Random)
	if err != nil {
		return ClientHashFailed
	}
	return writeReason(WriteFile(d.Path, h.Format(), d.Owner))
}

// writeReason: a refused permission is not_root, any other failure write_failed.
func writeReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, os.ErrPermission):
		return ClientNotRoot
	}
	return ClientWriteFailed
}

// Clear removes the login file; it returns "" or a refusal code.
func Clear(d ClientDeps) string {
	return writeReason(RemoveFile(d.Path))
}

// ReadPassword reads one line: MinPassword..MaxPassword bytes, an optional "\n" at the end and
// nothing after it, no NUL, CR or other control byte.
func ReadPassword(in io.Reader) ([]byte, string) {
	buf := make([]byte, MaxPassword+2)
	n, err := io.ReadFull(in, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		clear(buf)
		return nil, ClientRead
	}
	line := buf[:n]
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		if i != len(line)-1 {
			clear(buf)
			return nil, ClientLength // more than one line, or longer than allowed
		}
		line = line[:i]
	}
	if len(line) < MinPassword || len(line) > MaxPassword {
		clear(buf)
		return nil, ClientLength
	}
	for _, c := range line {
		if c < 0x20 || c == 0x7f {
			clear(buf)
			return nil, ClientBadByte
		}
	}
	out := bytes.Clone(line)
	clear(buf)
	return out, ""
}
