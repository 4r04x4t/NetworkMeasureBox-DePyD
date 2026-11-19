package netns

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"nmb/internal/testbed/tier"
)

// maxSubordinate is the most subordinate ids a bed maps (brief F-06 5.4.1: count at most 65,536).
const maxSubordinate = 65536

// helperDirs are the folders searched for newuidmap and newgidmap, by absolute path only (never
// PATH): the shadow suite's uidmap package installs them in /usr/bin.
func helperDirs() []string { return []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} }

// sysFiles is what the Users plan reads of the machine; a test gives recorded files.
type sysFiles interface {
	read(path string) ([]byte, error)
	executable(path string) bool
	userName(uid uint32) (string, error)
}

type realSys struct{}

func (realSys) read(path string) ([]byte, error) { return os.ReadFile(filepath.Clean(path)) }

func (realSys) executable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}

func (realSys) userName(uid uint32) (string, error) {
	u, err := user.LookupId(u32(uid))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// notRun is a reason the bed cannot be made, with its detail; the zero value means none.
type notRun struct {
	Reason tier.Reason
	Detail string
}

// usersPlan is everything the parent needs to map a Users bed.
type usersPlan struct {
	uidmap, gidmap string
	sub, subg      idRange
}

// findHelper looks a helper up by absolute path.
func findHelper(sys sysFiles, name string) (string, bool) {
	for _, d := range helperDirs() {
		p := filepath.Join(d, name)
		if sys.executable(p) {
			return p, true
		}
	}
	return "", false
}

// subordinate finds the user's range in a subuid(5) or subgid(5) file: lines name:start:count
// or uid:start:count (both files are keyed by the user's name or uid, never by a gid, as
// newgidmap reads them); the first match counts, capped at maxSubordinate ids.
func subordinate(content []byte, name string, id uint32) (idRange, bool) {
	for _, line := range strings.Split(string(content), "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 3 || (f[0] != name && f[0] != u32(id)) {
			continue
		}
		start, err1 := strconv.ParseUint(f[1], 10, 32)
		count, err2 := strconv.ParseUint(f[2], 10, 32)
		if err1 != nil || err2 != nil || count == 0 || start == 0 {
			continue
		}
		return idRange{Start: uint32(start), Count: uint32(min(count, maxSubordinate))}, true
	}
	return idRange{}, false
}

// planUsers checks what a bed with n users needs (5.4.1 point 4): the helpers, and a range in
// both files large enough for users 1..n-1. Exactly n-1 subordinate ids are mapped (least
// privilege), so the bed's gids are 0..n-1, which is what each node's ping_group_range allows.
func planUsers(sys sysFiles, uid uint32, n int) (usersPlan, notRun) {
	um, ok1 := findHelper(sys, "newuidmap")
	gm, ok2 := findHelper(sys, "newgidmap")
	if !ok1 || !ok2 {
		return usersPlan{}, notRun{tier.ReasonNewuidmapMissing, "newuidmap or newgidmap not found in " + strings.Join(helperDirs(), ", ")}
	}
	name, err := sys.userName(uid)
	if err != nil {
		name = ""
	}
	p := usersPlan{uidmap: um, gidmap: gm}
	subu, err1 := sys.read("/etc/subuid")
	subg, err2 := sys.read("/etc/subgid")
	var okU, okG bool
	if err1 == nil && err2 == nil {
		p.sub, okU = subordinate(subu, name, uid)
		p.subg, okG = subordinate(subg, name, uid)
	}
	if !okU || !okG {
		return usersPlan{}, notRun{tier.ReasonNoSubordinateIDs, "no range for uid " + u32(uid) + " in /etc/subuid and /etc/subgid"}
	}
	need := uint32(n - 1) // #nosec G115 -- n is checked by Users to be 2..65537
	if p.sub.Count < need || p.subg.Count < need {
		return usersPlan{}, notRun{tier.ReasonNoSubordinateIDs, fmt.Sprintf("%d users need %d subordinate ids, the ranges have %d and %d", n, need, p.sub.Count, p.subg.Count)}
	}
	p.sub.Count, p.subg.Count = need, need
	return p, notRun{}
}

// writeMaps runs newuidmap and newgidmap for the child: 0 to the caller, 1.. to the range. A
// refusal by the kernel (EPERM, as inside F-00's offline wrapper) is "not run" with the helper's
// message; any other failure is an error.
func (p usersPlan) writeMaps(pid int, uid, gid uint32) (notRun, error) {
	for _, h := range []struct {
		path string
		id   uint32
		r    idRange
	}{{p.uidmap, uid, p.sub}, {p.gidmap, gid, p.subg}} {
		args := []string{strconv.Itoa(pid), "0", u32(h.id), "1", "1", u32(h.r.Start), u32(h.r.Count)}
		var stderr bytes.Buffer
		cmd := exec.Command(h.path, args...) // #nosec G204 -- the shadow helper by absolute path, numeric arguments only
		cmd.Stderr = &stderr
		cmd.Env = []string{}
		err := cmd.Run()
		var exitErr *exec.ExitError
		if nr, isNotRun := classifyMapError(errors.As(err, &exitErr), stderr.String()); isNotRun {
			return nr, nil
		}
		if err != nil {
			return notRun{}, fmt.Errorf("netns: %s %s: %w: %s", filepath.Base(h.path), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
	}
	return notRun{}, nil
}

// classifyMapError turns the helper's refusal by the kernel into its not-run reason: the helper
// ran and exited non-zero, and its message names EPERM ("write to uid_map failed: Operation not
// permitted", as inside F-00's offline wrapper, brief 8.4).
func classifyMapError(exitedNonZero bool, stderr string) (notRun, bool) {
	if !exitedNonZero {
		return notRun{}, false
	}
	if strings.Contains(strings.ToLower(stderr), strings.ToLower(syscall.EPERM.Error())) {
		return notRun{tier.ReasonNewuidmapRefused, strings.TrimSpace(stderr)}, true
	}
	return notRun{}, false
}

// cloneRefused reports whether starting the child failed because the kernel or a sandbox
// refuses new user namespaces (5.4.1 point 4, 5.4.7), and with which errno: EPERM (a sandbox,
// a sysctl), ENOSPC (user.max_user_namespaces), EUSERS (nesting), EINVAL and ENOSYS (no user
// namespaces; QEMU user mode). EACCES is not among them: clone(2) does not give it, execve(2)
// does, and a test binary that cannot be executed is a failure, not "not run".
func cloneRefused(err error) (syscall.Errno, bool) {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return 0, false
	}
	switch errno {
	case syscall.EPERM, syscall.EINVAL, syscall.ENOSPC, syscall.EUSERS, syscall.ENOSYS:
		return errno, true
	}
	return 0, false
}
