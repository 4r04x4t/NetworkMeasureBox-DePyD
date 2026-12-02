// Package drop gives up root for good (package RT-BOT-1, brief D3, B-R13): the Telegram bot is
// started by procd as root, reads its two root-owned files, and then becomes its own user
// before it opens a socket or parses a byte from outside. Drop sets the groups, the gid and the
// uid, and then checks instead of believing: the ids are what was set, root cannot be had
// back, and no capability is left. Only Drop makes a Proof, and the bot's network side asks
// for one.
package drop

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// Identity is the user the process becomes: its uid, its gid and its supplementary groups.
type Identity struct {
	UID, GID int
	Groups   []int
}

// Sys is the part of the system Drop talks to; the tests replace it.
type Sys interface {
	Setgroups([]int) error
	Setgid(int) error
	Setuid(int) error
	Getuid() int
	Geteuid() int
	Getgid() int
	Getegid() int
	Getgroups() ([]int, error)
	// Status is the kernel's status text of this process (proc(5), /proc/self/status).
	Status() ([]byte, error)
}

// Errors of Drop and Proof.Check: codes, never a system text.
var (
	ErrIdentity  = errors.New("drop: the identity to drop to is root's or not set")
	ErrNotRoot   = errors.New("drop: not started as root")
	ErrSet       = errors.New("drop: an id could not be set")
	ErrIncorrect = errors.New("drop: the ids are not the ones set")
	ErrRegained  = errors.New("drop: root can be had back")
	ErrCaps      = errors.New("drop: a capability is left")
	ErrNoProof   = errors.New("drop: privileges were not dropped")
	ErrSandbox   = errors.New("drop: no_new_privs or the seccomp filter is not on")
)

// Proof says that Drop ran to its end in this process. The zero value is refused by Check.
type Proof struct{ uid int }

// Drop becomes id and checks that the change is complete and cannot be undone. The caller is
// root (uid 0): any other start is refused, as the secret file could then not have been
// root-only to begin with.
func Drop(sys Sys, id Identity) (Proof, error) {
	if id.UID <= 0 || id.GID <= 0 || slices.Contains(id.Groups, 0) {
		return Proof{}, ErrIdentity
	}
	if sys.Geteuid() != 0 {
		return Proof{}, ErrNotRoot
	}
	// the order matters: the groups and the gid need the privilege the uid change gives up
	if err := sys.Setgroups(id.Groups); err != nil {
		return Proof{}, fmt.Errorf("%w: groups", ErrSet)
	}
	if err := sys.Setgid(id.GID); err != nil {
		return Proof{}, fmt.Errorf("%w: gid", ErrSet)
	}
	if err := sys.Setuid(id.UID); err != nil {
		return Proof{}, fmt.Errorf("%w: uid", ErrSet)
	}
	if err := verify(sys, id); err != nil {
		return Proof{}, err
	}
	return Proof{uid: id.UID}, nil
}

// verify checks the ids, tries to take root back and reads the capability sets.
func verify(sys Sys, id Identity) error {
	groups, err := sys.Getgroups()
	want := slices.Sorted(slices.Values(id.Groups))
	if err != nil || !slices.Equal(slices.Sorted(slices.Values(groups)), want) {
		return fmt.Errorf("%w: groups", ErrIncorrect)
	}
	if sys.Getuid() != id.UID || sys.Geteuid() != id.UID || sys.Getgid() != id.GID || sys.Getegid() != id.GID {
		return fmt.Errorf("%w: uid or gid", ErrIncorrect)
	}
	if sys.Setuid(0) == nil || sys.Setgid(0) == nil || sys.Getuid() != id.UID || sys.Geteuid() != id.UID {
		return ErrRegained
	}
	status, err := sys.Status()
	if err != nil {
		return fmt.Errorf("%w: not readable", ErrCaps)
	}
	for _, set := range []string{"CapPrm", "CapEff", "CapInh", "CapAmb"} {
		if v, ok := field(status, set); !ok || !allZero(v) {
			return fmt.Errorf("%w: %s", ErrCaps, set)
		}
	}
	return nil
}

// Check refuses the zero value and a process whose real, effective, saved or file-system uid
// is not the one dropped to: the bot's dial function calls it before every connection. It
// reads the kernel's status text and makes no id call, because the seccomp filter that is on
// by then refuses getuid and its kin (they are not in the allow list).
func (p Proof) Check(sys Sys) error {
	if p.uid <= 0 {
		return ErrNoProof
	}
	status, err := sys.Status()
	if err != nil {
		return ErrNoProof
	}
	uids, ok := field(status, "Uid")
	ids := bytes.Fields(uids)
	if !ok || len(ids) != statusIDs {
		return ErrNoProof
	}
	for _, id := range ids {
		if string(id) != strconv.Itoa(p.uid) {
			return ErrNoProof
		}
	}
	return nil
}

// statusIDs is how many ids the Uid line of the status text has: real, effective, saved, fs.
const statusIDs = 4

// Sandboxed checks, after the seccomp filter was installed, what the kernel says of this
// process: no_new_privs is set and the filter mode is on (Seccomp: 2).
func Sandboxed(sys Sys) error {
	status, err := sys.Status()
	if err != nil {
		return ErrSandbox
	}
	nnp, ok1 := field(status, "NoNewPrivs")
	sec, ok2 := field(status, "Seccomp")
	if !ok1 || !ok2 || string(nnp) != "1" || string(sec) != "2" {
		return ErrSandbox
	}
	return nil
}

// field is the value of one "Name:\tvalue" line of the status text.
func field(status []byte, name string) ([]byte, bool) {
	for _, line := range bytes.Split(status, []byte("\n")) {
		if rest, ok := bytes.CutPrefix(line, []byte(name+":")); ok {
			return bytes.TrimSpace(rest), true
		}
	}
	return nil, false
}

// allZero: a hexadecimal mask of at least one digit, every digit 0.
func allZero(v []byte) bool {
	return len(v) > 0 && len(bytes.Trim(v, "0")) == 0
}
