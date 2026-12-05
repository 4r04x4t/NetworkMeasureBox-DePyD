//go:build !router

package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"strings"
)

// Results and reasons (codes only; the page has their texts).
const (
	ResApplied   = "applied"
	ResRefused   = "refused"
	ResRejected  = "sshd_rejected"
	ResFailed    = "failed"
	ResReverted  = "reverted"
	ResConfirmed = "confirmed"

	ReasonNoKey     = "no_key"
	ReasonNoUnit    = "no_unit"
	ReasonNoPending = "no_pending"
	ReasonBadWant   = "bad_request"
)

// Account is a login-capable account (a login shell, an absolute home).
type Account struct{ Name, Home string }

// Effective is the server's effective settings for one user (sshd -T -C user=...), lower-case
// keys, the value as printed.
type Effective map[string]string

// System is the machine (the helper's real one; fakes in tests).
type System interface {
	Accounts() ([]Account, error)
	Effective(user string) (Effective, error)
	Test() error // sshd -t
	DropinPresent() bool
	WriteDropin() error
	RemoveDropin() error
	ReadKeys(file string) ([]byte, error) // bounded, never following a link
	UnitFound() bool
	Running() bool
	Enable() error
	Disable() error
	Reload() error
}

// Store keeps the root side's files.
type Store interface {
	LoadPending() (Pending, bool)
	SavePending(Pending) error
	ClearPending() error
	LoadStatus() Status
	SaveStatus(Status) error
}

// Applier runs one start of the helper.
type Applier struct {
	Sys   System
	Store Store
	Now   func() int64 // Unix seconds (wall: the pending window survives a reboot)
}

// Dropin is the drop-in's fixed content.
const Dropin = "# NetworkMeasureBox: keys only (owner's switch, brief P-16). Do not edit.\n" +
	"PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin prohibit-password\n"

var errRejected = errors.New("remote: the server did not take the drop-in")

// Run handles the request b (nil: none, only the window and the status) and publishes the
// status. It never returns an error: every outcome is in the status.
func (a *Applier) Run(b []byte) Status {
	st := a.Store.LoadStatus()
	if b != nil {
		sum := sha256.Sum256(b)
		seen := hex.EncodeToString(sum[:8])
		w, err := ParseWant(b)
		switch {
		case seen == st.Seen:
			// already handled (the timer starts the helper again on the same file)
		case err != nil:
			st.LastID, st.LastResult, st.Reason = "", ResRefused, ReasonBadWant
		default:
			st.LastID = w.ID
			st.LastResult, st.Reason = a.handle(w)
		}
		st.Seen = seen
	}
	if p, ok := a.Store.LoadPending(); ok && a.Now() >= p.Until {
		if err := a.set(p.Prev); err == nil {
			_ = a.Store.ClearPending()
			st.LastResult, st.Reason = ResReverted, ""
		} else {
			st.LastResult, st.Reason = ResFailed, code(err)
		}
	}
	return a.publish(st)
}

func code(err error) string {
	if errors.Is(err, errRejected) {
		return ResRejected
	}
	return "system"
}

func (a *Applier) current() State {
	return State{Enabled: a.Sys.Running(), KeysOnly: a.Sys.DropinPresent() && a.keysOnlyNow()}
}

func (a *Applier) keysOnlyNow() bool {
	e, err := a.Sys.Effective("root")
	return err == nil && takesDropin(e)
}

// takesDropin: the effective values are those of the drop-in (an earlier file can win).
func takesDropin(e Effective) bool {
	p := e["permitrootlogin"]
	return e["passwordauthentication"] == "no" && e["kbdinteractiveauthentication"] == "no" &&
		(p == "prohibit-password" || p == "without-password" || p == "no")
}

func (a *Applier) handle(w Want) (string, string) {
	if w.Confirm {
		p, ok := a.Store.LoadPending()
		if !ok || p.ID != w.ID {
			return ResRefused, ReasonNoPending
		}
		_ = a.Store.ClearPending()
		return ResConfirmed, ""
	}
	if !a.Sys.UnitFound() {
		return ResRefused, ReasonNoUnit
	}
	target := State{Enabled: w.Enabled, KeysOnly: w.KeysOnly}
	if target.KeysOnly && a.KeyAccounts() == 0 {
		return ResRefused, ReasonNoKey
	}
	prev := a.current()
	if p, ok := a.Store.LoadPending(); ok {
		prev = p.Prev // the last confirmed state stays the way back
	}
	if err := a.set(target); err != nil {
		_ = a.set(prev)
		if errors.Is(err, errRejected) {
			return ResRejected, ""
		}
		return ResFailed, "system"
	}
	if (prev.Enabled && !target.Enabled) || (target.KeysOnly && !prev.KeysOnly) {
		if err := a.Store.SavePending(Pending{ID: w.ID, Until: a.Now() + int64(w.ConfirmS), Prev: prev}); err != nil {
			_ = a.set(prev)
			return ResFailed, "system"
		}
	} else {
		_ = a.Store.ClearPending()
	}
	return ResApplied, ""
}

// set brings the machine to s: the drop-in (checked by sshd -t and sshd -T), then the unit.
func (a *Applier) set(s State) error {
	if s.KeysOnly {
		if err := a.Sys.WriteDropin(); err != nil {
			return err
		}
		if a.Sys.Test() != nil || !a.keysOnlyNow() {
			_ = a.Sys.RemoveDropin()
			return errRejected
		}
	} else if a.Sys.DropinPresent() {
		if err := a.Sys.RemoveDropin(); err != nil {
			return err
		}
	}
	if !s.Enabled {
		return a.Sys.Disable()
	}
	if err := a.Sys.Enable(); err != nil {
		return err
	}
	return a.Sys.Reload()
}

func (a *Applier) publish(st Status) Status {
	st.Unit = "missing"
	if a.Sys.UnitFound() {
		st.Unit = "found"
	}
	cur := a.current()
	st.Running, st.KeysOnly, st.Accounts = cur.Enabled, cur.KeysOnly, a.KeyAccounts()
	st.PendingID, st.PendingUntil = "", 0
	if p, ok := a.Store.LoadPending(); ok {
		st.PendingID, st.PendingUntil = p.ID, p.Until
	}
	st.Checked = a.Now()
	_ = a.Store.SaveStatus(st)
	return st
}

// KeyAccounts counts the accounts that may log in and have a key in a file the server reads
// for them (their effective AuthorizedKeysFile, AllowUsers and DenyUsers).
func (a *Applier) KeyAccounts() int {
	accts, err := a.Sys.Accounts()
	if err != nil {
		return 0
	}
	n := 0
	for _, ac := range accts {
		e, err := a.Sys.Effective(ac.Name)
		if err != nil || listed(e["denyusers"], ac.Name) || (e["allowusers"] != "" && !listed(e["allowusers"], ac.Name)) {
			continue
		}
		for _, f := range keyFiles(e["authorizedkeysfile"], ac) {
			if b, err := a.Sys.ReadKeys(f); err == nil && HasKey(b) {
				n++
				break
			}
		}
	}
	return n
}

func listed(list, name string) bool {
	for _, f := range strings.Fields(list) {
		if f == name {
			return true
		}
	}
	return false
}

// keyFiles expands AuthorizedKeysFile (%h, %u, %%; relative to the home); "none" is none.
func keyFiles(v string, ac Account) []string {
	if v == "" {
		v = ".ssh/authorized_keys .ssh/authorized_keys2"
	}
	var out []string
	for _, f := range strings.Fields(v) {
		if f == "none" || strings.Contains(f, "%") && !validTokens(f) {
			continue
		}
		f = strings.NewReplacer("%%", "%", "%h", ac.Home, "%u", ac.Name).Replace(f)
		if !strings.HasPrefix(f, "/") {
			f = path.Join(ac.Home, f)
		}
		out = append(out, path.Clean(f))
	}
	return out
}

func validTokens(f string) bool {
	for i := 0; i < len(f); i++ {
		if f[i] == '%' {
			if i+1 >= len(f) || !strings.ContainsRune("%hu", rune(f[i+1])) {
				return false
			}
			i++
		}
	}
	return true
}

// HasKey reports a line with a public key (options before it allowed).
func HasKey(b []byte) bool {
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		for _, f := range bytes.Fields(line) {
			if bytes.HasPrefix(f, []byte("ssh-")) || bytes.HasPrefix(f, []byte("ecdsa-")) || bytes.HasPrefix(f, []byte("sk-")) {
				return true
			}
		}
	}
	return false
}
