package netns

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// What the child-side check finds (brief F-06 5.4.1, "Fail closed"). Any finding refuses the bed.
const (
	FindSameUserNS     = "same-user-namespace"    // the user namespace is the parent's
	FindSameNetNS      = "same-network-namespace" // the network namespace is the parent's
	FindForeignNetNS   = "network-namespace-not-owned"
	FindInitialMap     = "initial-user-namespace" // uid_map is the initial namespace's 0 0 4294967295
	FindUnexpectedMap  = "unexpected-id-map"      // uid_map or gid_map is not the bed's map
	FindUnreadable     = "unreadable"             // a namespace file could not be read
	FindParentGone     = "parent-gone"            // stage 2 of a Users bed: the process that released it no longer holds its pipe
	initialMapLine     = "0 0 4294967295"
	nsGetUserNSIoctl   = unix.NS_GET_USERNS
	procSelfNSUser     = "/proc/self/ns/user"
	procSelfNSNet      = "/proc/self/ns/net"
	procSelfUIDMap     = "/proc/self/uid_map"
	procSelfGIDMap     = "/proc/self/gid_map"
	procThreadSelfNet  = "/proc/thread-self/ns/net"
	procSelfStatusPath = "/proc/self/status"
)

// procView is what the check reads of the process; the real one reads /proc/self, a test gives
// recorded values.
type procView interface {
	ns(kind string) (nsID, error)
	netOwnedByOwnUser() (bool, error)
	idMap(kind string) (string, error)
}

// realProc reads the calling process's own /proc files.
type realProc struct{}

func (realProc) ns(kind string) (nsID, error) {
	var st syscall.Stat_t
	if err := syscall.Stat("/proc/self/ns/"+kind, &st); err != nil {
		return nsID{}, fmt.Errorf("netns: %s namespace: %w", kind, err)
	}
	return nsID{Dev: uint64(st.Dev), Ino: st.Ino}, nil // #nosec G115 -- Dev is unsigned on every Linux arch Go builds for
}

// netOwnedByOwnUser asks the kernel for the user namespace that owns this process's network
// namespace (NS_GET_USERNS, ioctl_nsfs(2)) and compares it with the process's own.
func (realProc) netOwnedByOwnUser() (bool, error) {
	f, err := os.Open(procSelfNSNet)
	if err != nil {
		return false, fmt.Errorf("netns: %w", err)
	}
	defer func() { _ = f.Close() }()
	owner, err := unix.IoctlRetInt(int(f.Fd()), nsGetUserNSIoctl) // #nosec G115 -- a descriptor fits an int
	if errors.Is(err, unix.EPERM) {
		return false, nil // the owner is outside this process's user namespace: not its own
	}
	if err != nil {
		return false, fmt.Errorf("netns: NS_GET_USERNS: %w", err)
	}
	defer func() { _ = unix.Close(owner) }()
	var a, b unix.Stat_t
	if err := unix.Fstat(owner, &a); err != nil {
		return false, fmt.Errorf("netns: %w", err)
	}
	if err := unix.Stat(procSelfNSUser, &b); err != nil {
		return false, fmt.Errorf("netns: %w", err)
	}
	return a.Dev == b.Dev && a.Ino == b.Ino, nil
}

func (realProc) idMap(kind string) (string, error) {
	p := procSelfUIDMap
	if kind == "gid" {
		p = procSelfGIDMap
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("netns: %w", err)
	}
	return string(b), nil
}

// mapLines normalises an id map to lines of single-spaced fields.
func mapLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			out = append(out, strings.Join(f, " "))
		}
	}
	return out
}

// expectedMap is the bed's map: 0 to the parent's id, and with Users 1.. to the subordinate range.
func expectedMap(id uint32, users bool, sub idRange) []string {
	out := []string{"0 " + u32(id) + " 1"}
	if users {
		out = append(out, "1 "+u32(sub.Start)+" "+u32(sub.Count))
	}
	return out
}

// nsFindings checks that the process is in namespaces of its own (point 1 of 5.4.1): user and
// network namespace differ from the parent's, and the network namespace belongs to its own user
// namespace, so even full capabilities reach nothing outside the bed.
func nsFindings(m marker, v procView) []string {
	var out []string
	user, err1 := v.ns("user")
	net, err2 := v.ns("net")
	owned, err3 := v.netOwnedByOwnUser()
	if err1 != nil || err2 != nil || err3 != nil {
		return []string{FindUnreadable}
	}
	if user == m.UserNS {
		out = append(out, FindSameUserNS)
	}
	if net == m.NetNS {
		out = append(out, FindSameNetNS)
	}
	if !owned {
		out = append(out, FindForeignNetNS)
	}
	return out
}

// mapFindings checks the uid and gid maps (point 2): never the initial namespace's map, always
// exactly the bed's.
func mapFindings(m marker, v procView) []string {
	uid, err1 := v.idMap("uid")
	gid, err2 := v.idMap("gid")
	if err1 != nil || err2 != nil {
		return []string{FindUnreadable}
	}
	var out []string
	ul, gl := mapLines(uid), mapLines(gid)
	if len(ul) == 1 && ul[0] == initialMapLine {
		out = append(out, FindInitialMap)
	}
	if !equalLines(ul, expectedMap(m.UID, m.Users, m.SubUID)) || !equalLines(gl, expectedMap(m.GID, m.Users, m.SubGID)) {
		out = append(out, FindUnexpectedMap)
	}
	return out
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// childFindings is the whole child-side check, in the order of 5.4.1: namespaces, then maps.
func childFindings(m marker, v procView) []string {
	return append(nsFindings(m, v), mapFindings(m, v)...)
}

// roleFindings is the check of a role child: the bed's whole check, or for a nested role (in a
// user namespace nested in the bed, whose network namespace is the bed's) the namespaces check
// without the ownership part, and a map check of its own: one line that maps to id 0 of the
// parent user namespace, which is the bed's uid 0. No process outside a bed can map that: in the
// host it is real root, and an unprivileged "unshare -r" maps to the caller's own uid.
func roleFindings(r roleMarker, v procView) []string {
	if !r.Nested {
		return childFindings(r.Bed, v)
	}
	var out []string
	for _, f := range nsFindings(r.Bed, v) {
		if f != FindForeignNetNS {
			out = append(out, f)
		}
	}
	return append(out, nestedMapFindings(v)...)
}

// nestedMapFindings checks a nested role's uid and gid maps: never the initial map, and each one
// line "<id> 0 1".
func nestedMapFindings(v procView) []string {
	uid, err1 := v.idMap("uid")
	gid, err2 := v.idMap("gid")
	if err1 != nil || err2 != nil {
		return []string{FindUnreadable}
	}
	var out []string
	if ul := mapLines(uid); len(ul) == 1 && ul[0] == initialMapLine {
		out = append(out, FindInitialMap)
	}
	for _, m := range [][]string{mapLines(uid), mapLines(gid)} {
		if f := strings.Fields(strings.Join(m, "\n")); len(m) != 1 || len(f) != 3 || f[1] != "0" || f[2] != "1" {
			return append(out, FindUnexpectedMap)
		}
	}
	return out
}

// refuseRealRoot is the parent's own refusal (KF-0001): the namespace tier never starts as
// real root.
func refuseRealRoot(realUID int) error {
	if realUID == 0 {
		return fmt.Errorf("netns: refused: the test runs as real root (uid 0); the namespace tier runs as the plain user (fault KF-0001)")
	}
	return nil
}
