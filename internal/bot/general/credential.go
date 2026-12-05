//go:build !router

package general

import (
	"bytes"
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
	if why := checkCredFile(fd, uid); why != "" {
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

// credGroupRead is the one group bit the credential may have: systemd (259 and 262 seen,
// package BOT-LIVE) hands LoadCredential= copies over as root:root 0440 and lets the service's
// user read them through an ACL. Every other group bit and every bit for others is refused.
const credGroupRead = 0o040

// checkCredFile is checkFD for the credential file, with group read taken only in systemd's
// own form (owner root, group root).
func checkCredFile(fd int, uid uint32) secret.Reason {
	if why := checkFD(fd, uid, syscall.S_IFREG, groupOthersAll&^credGroupRead); why != "" {
		return why
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return secret.ReasonIO
	}
	return credGroupOK(st.Mode, st.Uid, st.Gid)
}

// credGroupOK: a group-readable credential must be root's in root's group.
func credGroupOK(mode, uid, gid uint32) secret.Reason {
	if mode&credGroupRead != 0 && (uid != 0 || gid != 0) {
		return secret.ReasonMode
	}
	return ""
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
// (never an argument; on a terminal with the echo off). A line's key replaces that key of the
// stored file; the stored file's other lines are kept, so one field (chat_ids, language, ...)
// can be changed without typing the token again (package S-11h). Without a stored file the
// token is required. The result is checked as a whole, then lock (the seccomp filter: nothing
// but the write may follow) and the file written 0600 for owner. It prints "bot-secret: set"
// and never a byte of the input or the file.
func SetSecret(in SecretInput, place secret.Owner, path string, lock func() error, stdout, stderr io.Writer) int {
	if in.Terminal {
		if in.EchoOff == nil {
			return refusedSecret(stderr, "set-secret", secret.ReasonTerminal)
		}
		restore, err := in.EchoOff()
		if err != nil {
			return refusedSecret(stderr, "set-secret", secret.ReasonTerminal)
		}
		_, _ = io.WriteString(stderr, "nmb-bot: type the lines to set (nothing is shown), then Ctrl-D\n")
		data, why := readLines(in.In)
		restore()
		return mergeAndStore(data, why, place, path, lock, stdout, stderr)
	}
	data, why := readLines(in.In)
	return mergeAndStore(data, why, place, path, lock, stdout, stderr)
}

// readLines reads the input, at most secret.MaxBytes; the caller clears it.
func readLines(in io.Reader) ([]byte, secret.Reason) {
	data, err := io.ReadAll(io.LimitReader(in, secret.MaxBytes+1))
	switch {
	case err != nil:
		clear(data)
		return nil, secret.ReasonIO
	case len(data) > secret.MaxBytes:
		clear(data)
		return nil, secret.ReasonOversized
	}
	return data, ""
}

// mergeAndStore puts the stored file's lines whose keys the input does not name under the
// input, checks the whole and stores it.
func mergeAndStore(data []byte, why secret.Reason, owner secret.Owner, path string, lock func() error, stdout, stderr io.Writer) int {
	defer clear(data)
	if why != "" {
		return refusedSecret(stderr, "set-secret", why)
	}
	old, oldWhy := secret.ReadBytes(path, owner, secret.MaxBytes, groupOthersAll)
	defer clear(old)
	if oldWhy != "" && oldWhy != secret.ReasonMissing {
		return refusedSecret(stderr, "set-secret", oldWhy) // a stored file that is not as it must be is not merged
	}
	merged, why := MergeSecret(old, data)
	defer clear(merged)
	if why != "" {
		return refusedSecret(stderr, "set-secret", why)
	}
	return storeSecret(merged, "", owner, path, lock, stdout, stderr)
}

// MergeSecret is the new file: the stored lines whose keys new does not name, then new's lines;
// the whole must parse (secret.Parse). A line of new without "=" is refused before anything is
// merged. The caller clears the result.
func MergeSecret(stored, next []byte) ([]byte, secret.Reason) {
	named := map[string]bool{}
	var out []byte
	for _, line := range bytes.Split(next, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		key, _, ok := bytes.Cut(line, []byte("="))
		if !ok {
			clear(out)
			return nil, secret.ReasonBadLine
		}
		named[string(bytes.TrimSpace(key))] = true
	}
	for _, line := range bytes.Split(stored, []byte("\n")) {
		key, _, ok := bytes.Cut(line, []byte("="))
		if !ok || named[string(bytes.TrimSpace(key))] {
			continue
		}
		out = append(append(out, line...), '\n')
	}
	for _, line := range bytes.Split(next, []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			out = append(append(out, line...), '\n')
		}
	}
	if len(out) > secret.MaxBytes {
		clear(out)
		return nil, secret.ReasonOversized
	}
	s, why := secret.Parse(out)
	s.Token.Wipe()
	if why != "" {
		clear(out)
		return nil, why
	}
	return out, ""
}

func storeSecret(data []byte, why secret.Reason, owner secret.Owner, path string, lock func() error, stdout, stderr io.Writer) int {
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
