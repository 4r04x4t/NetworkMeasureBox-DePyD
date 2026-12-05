//go:build !router

package login

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nmb/internal/web/lite"
)

// The owner's password change from the web page (package S-01h, brief D1, D6, D7, D11): the
// current password is checked through the login's limiter, the new hash goes to the daemon's
// own file, every session ends and the caller gets a new one (rotation, no fixation).

// ChangeResult is the outcome of a change.
type ChangeResult uint8

const (
	ChangeOK          ChangeResult = iota + 1
	ChangeNoSession                // the token names no live session
	ChangeManaged                  // root's file decides: the page cannot change it
	ChangeNoLogin                  // a login file is refused: no login at all
	ChangeBadCurrent               // the current password is wrong (a login failure)
	ChangeLocked                   // the source is locked out
	ChangeBusy                     // another change or password check runs (no hash ran)
	ChangeUnavailable              // the new file could not be written; nothing changed
)

// ChangeAnswer is a change's outcome; Token is the caller's new session after ChangeOK.
type ChangeAnswer struct {
	Result ChangeResult
	Retry  time.Duration
	Token  string
	MaxAge time.Duration
}

// Codes of a new password that is refused (CheckNew); "" when it is taken.
const (
	NewLength  = "length"
	NewControl = "control_char"
	NewWeak    = "weak"
	NewSame    = "same"
)

// CheckNew checks a new password before anything is hashed (F-04e type pass; brief D4, D9):
// not the factory default and not on weak, MinPassword..MaxPassword bytes, no control byte,
// not the current password.
func CheckNew(current, next []byte, weak []string) string {
	if subtle.ConstantTimeCompare(next, []byte(DefaultPassword)) == 1 {
		return NewWeak
	}
	for _, w := range weak {
		if subtle.ConstantTimeCompare(next, []byte(w)) == 1 {
			return NewWeak
		}
	}
	if len(next) < MinPassword || len(next) > MaxPassword {
		return NewLength
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f {
			return NewControl
		}
	}
	if subtle.ConstantTimeCompare(next, current) == 1 {
		return NewSame
	}
	return ""
}

// Change replaces the password of the session of token: current must be right (counted as a
// login try of peer), next must already have passed CheckNew. Both are cleared. allowDefault is
// D5(a) for the request, as at the login: from a peer that does not meet it the factory
// password is a wrong current password (review M4).
func (g *General) Change(peer netip.Addr, token string, current, next []byte, allowDefault bool) ChangeAnswer {
	defer clear(next)
	if !g.changing.TryLock() {
		clear(current)
		return ChangeAnswer{Result: ChangeBusy, Retry: hashSpacing}
	}
	defer g.changing.Unlock()
	if !g.Check(token) {
		clear(current)
		return ChangeAnswer{Result: ChangeNoSession}
	}
	switch g.read().src {
	case SourceRoot:
		clear(current)
		return ChangeAnswer{Result: ChangeManaged}
	case SourceRefused:
		clear(current)
		return ChangeAnswer{Result: ChangeNoLogin}
	}
	if a, ok := changeRefusal(g.attempt(peer, current, false, allowDefault)); !ok {
		return a
	}
	g.hashes.Add(1)
	h, err := NewHash(next, g.iter, g.l.cfg.Random)
	if err != nil {
		return ChangeAnswer{Result: ChangeUnavailable}
	}
	content := h.Format()
	if err := WriteOwn(g.ownPath, content); err != nil {
		return ChangeAnswer{Result: ChangeUnavailable}
	}
	return g.rotate(content)
}

// changeRefusal maps the check of the current password; ok when it was right.
func changeRefusal(a lite.LoginAnswer) (ChangeAnswer, bool) {
	switch a.Result {
	case lite.LoginOK:
		return ChangeAnswer{}, true
	case lite.LoginFailed:
		return ChangeAnswer{Result: ChangeBadCurrent}, false
	case lite.LoginLocked:
		return ChangeAnswer{Result: ChangeLocked, Retry: a.Retry}, false
	case lite.LoginBusy:
		return ChangeAnswer{Result: ChangeBusy, Retry: a.Retry}, false
	case lite.LoginNoLogin:
		return ChangeAnswer{Result: ChangeNoLogin}, false
	}
	return ChangeAnswer{Result: ChangeUnavailable}, false
}

// rotate records the new file's digest, ends every session and opens the caller's new one, in
// one critical section (D11): the next recheck sees the same digest and ends nothing.
func (g *General) rotate(content []byte) ChangeAnswer {
	l := g.l
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	g.clearAll()
	l.seen, l.seenSet, l.checked, l.checkedAt = digestOf(tagOwn, content), true, true, now
	a := g.open(now, false)
	if a.Result != lite.LoginOK {
		return ChangeAnswer{Result: ChangeUnavailable}
	}
	return ChangeAnswer{Result: ChangeOK, Token: a.Token, MaxAge: a.MaxAge}
}

// ownPerm is the mode of the daemon's own login file (D1).
const ownPerm = 0o600

// WriteOwn replaces path with content atomically as the calling user's file, mode 0600 (D1): a
// new file next to it made with O_EXCL and O_NOFOLLOW (a stale one, or a link there, is removed
// first, never followed), mode set on the descriptor, written and synced, renamed over path,
// and the folder synced. No chown: the daemon owns what it creates.
func WriteOwn(path string, content []byte) error { return writeOwn(path, content, nil) }

// writeOwn is WriteOwn; afterRemove, when set, runs between the removal of a stale temporary
// file and the exclusive create (the tests' seam for a file planted in that gap).
func writeOwn(path string, content []byte, afterRemove func(tmp string)) error {
	if len(content) > MaxFileSize {
		return errors.New("login: content too long")
	}
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(tmp), err)
	}
	if afterRemove != nil {
		afterRemove(tmp)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, ownPerm) // #nosec G304 -- next to the daemon's own login file; O_EXCL, no link followed
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(tmp), err)
	}
	err = fillOwn(f, content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(path))
}

func fillOwn(f *os.File, content []byte) error {
	if err := f.Chmod(ownPerm); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

// ClearAll removes root's file and the daemon's own file (D3: nmbd --web-password-clear, the
// box goes back to the factory default with the forced change). It returns "" or a refusal
// code of the client.
func ClearAll(d ClientDeps, ownPath string) string {
	// the own file first: a failure on root's file then leaves root's file, the stronger
	// state, never root's file gone and an old own password promoted (review M7)
	if r := writeReason(removeOwn(ownPath)); r != "" {
		return r
	}
	return writeReason(RemoveFile(d.Path))
}

// SetRoot is nmbd --web-password of the general build (D3): root's file is written and then the
// own file removed, so the two commands have one meaning each.
func SetRoot(d ClientDeps, ownPath string) string {
	if r := Set(d); r != "" {
		return r
	}
	return writeReason(removeOwn(ownPath))
}

// removeOwn removes the own file; one that is not there (its folder included) is done.
func removeOwn(path string) error {
	err := os.Remove(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	return syncDir(filepath.Dir(path))
}
