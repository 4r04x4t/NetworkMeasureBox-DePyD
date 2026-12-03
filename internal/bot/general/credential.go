package general

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"nmb/internal/bot/secret"
)

// CredentialName is the name of the secret in the service's credentials folder: the unit says
// LoadCredential=bot-secret:/etc/nmb/bot-secret, so systemd (as root) reads the root-only file
// and hands the service a copy that only the service's user can read.
const CredentialName = "bot-secret"

// Mode bits a folder or the file may not have.
const (
	groupOthersWrite = 0o022
	groupOthersAll   = 0o077
	openDir          = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	openFile         = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC | syscall.O_NOCTTY
)

// ReadCredential reads the secret from the credentials folder dir (/run/credentials/<unit>):
// an absolute, clean path; the folder and the file opened without following a link and
// checked on their descriptors: owned by this process's user or by root, the folder not
// writable by group or others, the file regular with no group or other bit and at most
// secret.MaxBytes. Every refusal is a code.
func ReadCredential(dir string, uid uint32) (secret.Settings, secret.Reason) {
	if dir == "" {
		return secret.Settings{}, secret.ReasonMissing
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return secret.Settings{}, secret.ReasonNotRegular
	}
	dfd, err := syscall.Open(dir, openDir, 0)
	if err != nil {
		return secret.Settings{}, openReason(err)
	}
	defer func() { _ = syscall.Close(dfd) }()
	if why := checkFD(dfd, uid, syscall.S_IFDIR, groupOthersWrite); why != "" {
		return secret.Settings{}, why
	}
	fd, err := syscall.Openat(dfd, CredentialName, openFile, 0)
	if err != nil {
		return secret.Settings{}, openReason(err)
	}
	f := os.NewFile(uintptr(fd), CredentialName) // #nosec G115 -- a descriptor fits uintptr
	defer func() { _ = f.Close() }()
	if why := checkFD(fd, uid, syscall.S_IFREG, groupOthersAll); why != "" {
		return secret.Settings{}, why
	}
	data, err := io.ReadAll(io.LimitReader(f, secret.MaxBytes+1))
	defer clear(data)
	switch {
	case err != nil:
		return secret.Settings{}, secret.ReasonIO
	case len(data) > secret.MaxBytes:
		return secret.Settings{}, secret.ReasonOversized
	}
	return secret.Parse(data)
}

// checkFD is the fstat check: kind, owner (uid or root), no bit of refuse.
func checkFD(fd int, uid, kind, refuse uint32) secret.Reason {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return secret.ReasonIO
	}
	switch {
	case st.Mode&syscall.S_IFMT != kind:
		return secret.ReasonNotRegular
	case st.Uid != uid && st.Uid != 0:
		return secret.ReasonWrongOwner
	case st.Mode&refuse != 0:
		return secret.ReasonMode
	case kind == syscall.S_IFREG && st.Size > secret.MaxBytes:
		return secret.ReasonOversized
	}
	return ""
}

func openReason(err error) secret.Reason {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return secret.ReasonMissing
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENOTDIR):
		return secret.ReasonNotRegular
	}
	return secret.ReasonIO
}

// SecretInput is --set-secret's input: the reader, whether it is a terminal, and how to turn
// the terminal's echo off and on again (nil when it is no terminal).
type SecretInput struct {
	In       io.Reader
	Terminal bool
	// EchoOff turns the echo off and returns the function that turns it on again.
	EchoOff func() (restore func(), err error)
}

// SetSecret is "nmb-bot --set-secret" of the general build: the lines from standard input
// (never an argument; on a terminal with the echo off), checked, then lock (the seccomp
// filter: nothing but the write may follow) and the file written 0600 for owner. It prints
// "bot-secret: set" and never a byte of the input.
func SetSecret(in SecretInput, place secret.Owner, path string, lock func() error, stdout, stderr io.Writer) int {
	if in.Terminal {
		if in.EchoOff == nil {
			return refusedSecret(stderr, "set-secret", secret.ReasonTerminal)
		}
		restore, err := in.EchoOff()
		if err != nil {
			return refusedSecret(stderr, "set-secret", secret.ReasonTerminal)
		}
		_, _ = io.WriteString(stderr, "nmb-bot: type the lines (nothing is shown), then Ctrl-D\n")
		data, why := secret.ReadInput(in.In, false)
		restore()
		return storeSecret(data, why, place, path, lock, stdout, stderr)
	}
	data, why := secret.ReadInput(in.In, false)
	return storeSecret(data, why, place, path, lock, stdout, stderr)
}

func storeSecret(data []byte, why secret.Reason, owner secret.Owner, path string, lock func() error, stdout, stderr io.Writer) int {
	defer clear(data)
	if why != "" {
		return refusedSecret(stderr, "set-secret", why)
	}
	if lock() != nil {
		_, _ = io.WriteString(stderr, "nmb-bot: refused: no_seccomp_filter\n")
		return 1
	}
	if why := secret.Write(path, data, owner); why != "" {
		return refusedSecret(stderr, "set-secret", why)
	}
	_, _ = io.WriteString(stdout, "bot-secret: set\nthe bot reads it at its next start: systemctl restart nmb-bot\n")
	return 0
}

// ClearSecret is "nmb-bot --clear-secret".
func ClearSecret(path string, lock func() error, stdout, stderr io.Writer) int {
	if lock() != nil {
		_, _ = io.WriteString(stderr, "nmb-bot: refused: no_seccomp_filter\n")
		return 1
	}
	if why := secret.Remove(path); why != "" {
		return refusedSecret(stderr, "clear-secret", why)
	}
	_, _ = io.WriteString(stdout, "bot-secret: cleared\nstop the bot: systemctl stop nmb-bot\n")
	return 0
}

func refusedSecret(stderr io.Writer, op string, why secret.Reason) int {
	_, _ = fmt.Fprintf(stderr, "nmb-bot: %s: refused: %s\n", op, why)
	return 1
}

// LookupUID finds the first line of a passwd file whose name is name and gives its uid; false
// when there is none, its uid is no number of 32 bits, or it is root's.
func LookupUID(passwd []byte, name string) (uint32, bool) {
	for _, line := range strings.Split(string(passwd), "\n") {
		f := strings.Split(line, ":")
		if len(f) < passwdFields || f[0] != name {
			continue
		}
		u, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil || u == 0 {
			return 0, false
		}
		return uint32(u), true
	}
	return 0, false
}

// passwdFields is the least number of fields of a passwd line: name, password, uid, gid.
const passwdFields = 4
