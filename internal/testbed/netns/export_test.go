package netns

import (
	"os"
	"testing"

	"nmb/internal/testbed/nl"
)

// Hooks for the external tests of this package (package netns_test); they exist only in the
// test binary.

// ParentNamespaces are the parent's user and network namespace ids as dev:inode, from the
// bed's marker (the bed cannot read the parent's /proc files: EACCES).
func (b *Bed) ParentNamespaces() (user, net string) { return b.m.UserNS.String(), b.m.NetNS.String() }

// ParentPID is the test process's pid as the test process sees it (from the bed's marker).
func (b *Bed) ParentPID() int { return b.m.PID }

// NSID is the dev:inode id of one of this process's namespaces ("user", "net").
func NSID(t testing.TB, kind string) string {
	t.Helper()
	id, err := realProc{}.ns(kind)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return id.String()
}

// ParentPath runs the test process's side of a bed with n users (0: one user) on t, from the
// real-root refusal on, as netns.Run does outside a bed.
func ParentPath(t testing.TB, users int) {
	runParent(t, config{users: users}, entry{realUID: os.Getuid, start: startPath})
}

// StartPath is ParentPath without the real-root refusal (for a role that is uid 0 of a user
// namespace nested in the bed, which is not real root).
func StartPath(t testing.TB, users int) { startPath(t, config{users: users}) }

// NestedMappedBack runs the role in a user namespace nested in the bed and mapped back to the
// caller's uid without capabilities, the shape of F-00's offline wrapper.
func (b *Bed) NestedMappedBack(role string) ChildResult {
	return b.spawn(spawnSpec{role: role, node: b.main, nested: nestedMappedBack})
}

// NestedRoot runs the role as uid 0 of a user namespace nested in the bed.
func (b *Bed) NestedRoot(role string) ChildResult {
	return b.spawn(spawnSpec{role: role, node: b.main, nested: nestedRoot})
}

// ForgedMarkerChild starts the test binary for this test inside the bed with a bed marker
// (NMB_TESTBED_NETNS, no role), as a process that was never made a bed (5.4.1 "the marker alone
// is never trusted"; brief section 6: "the marker variable set in a process that is not in a bed
// is refused"). The marker names the bed's own user and network namespaces as the parent's and
// the bed's ids. Kinds:
//   - "same-namespaces": the child is in exactly those namespaces, as a test process with a stray
//     marker is in its own; the namespace check must refuse it (its map is the bed's, so only that
//     check stands between it and a bed);
//   - "not-owned": a user and a mount namespace of its own in the bed's network namespace, uid and
//     gid 0 mapped to the bed's 0, and a marker that expects that map and names another network
//     namespace as the parent's; only the ownership of its network namespace (NS_GET_USERNS) is
//     wrong, so only that check can refuse it;
//   - "other-map": user, network and mount namespaces of its own, uid and gid 0 mapped to the
//     bed's 0, which is not the bed's map; only the map check can refuse it;
//   - "stage-one-other-map": the same for a Users child that waits for its maps, with its release
//     byte on descriptor 3; the check after the maps were written must refuse it;
//   - "stage-two-parent-gone": a Users child after its second execve (stage 2) whose descriptor 3
//     is not a release pipe that the process that started it still holds open with nothing in it
//     (here the release byte is unread and the write end is closed once the child started); the
//     parent check of stage 2 (keepParentDeath) must refuse it before any other check of stage 2.
//
// Each child has a mount namespace of its own, so a fault in the checks can change no mount of
// the bed. The child's result comes back as its output and exit code.
func (b *Bed) ForgedMarkerChild(kind string) ChildResult {
	b.t.Helper()
	m := b.ownMarker()
	s := spawnSpec{node: b.main, nested: ownMount}
	switch kind {
	case "same-namespaces":
	case "not-owned":
		s.nested = nestedOwnMount
		m.UID, m.GID, m.NetNS = 0, 0, nsID{}
	case "other-map":
		s.nested = nestedOwnNet
	case "stage-one-other-map":
		s.nested = nestedOwnNet
		m.Stage, m.Users, m.SubUID, m.SubGID = 1, true, idRange{Start: 100000, Count: 1}, idRange{Start: 100000, Count: 1}
	case "stage-two-parent-gone":
		s.nested = nestedOwnNet
		m.Stage, m.Users, m.SubUID, m.SubGID = 2, true, idRange{Start: 100000, Count: 1}, idRange{Start: 100000, Count: 1}
	default:
		b.t.Fatalf("netns: ForgedMarkerChild(%q): unknown kind", kind)
	}
	s.marker = m.encode()
	return b.spawn(s)
}

// ownMarker is a marker that names this bed's own namespaces as the parent's, with its ids.
func (b *Bed) ownMarker() marker {
	b.t.Helper()
	user, err1 := realProc{}.ns("user")
	net, err2 := realProc{}.ns("net")
	if err1 != nil || err2 != nil {
		b.t.Fatalf("netns: %v %v", err1, err2)
	}
	return marker{Test: b.t.Name(), UID: b.m.UID, GID: b.m.GID, UserNS: user, NetNS: net, Tmp: "/", Opts: b.cfg.key()}
}

// ForgedRoleChild starts the test binary inside the bed with a role marker (NMB_TESTBED_NETNS_ROLE)
// for the role, as a process outside any bed that was given one (5.4.1: the marker is never
// trusted alone). The role marker's bed names the bed's own namespaces as its parent's. Kinds:
//   - "same-namespaces": in the bed's user and network namespaces (a mount namespace of its own);
//     the namespace check must refuse it;
//   - "nested-same": the same with the marker's nested flag set; the nested check must refuse it;
//   - "other-map": user, network and mount namespaces of its own, mapped to the bed's 0 (not the
//     bed's map); the map check must refuse it.
//
// The role must not run: its output must hold the refusal and nothing the role printed.
func (b *Bed) ForgedRoleChild(kind, role string) ChildResult {
	b.t.Helper()
	r := roleMarker{Test: b.t.Name(), Role: role, Bed: b.ownMarker()}
	s := spawnSpec{role: role, node: b.main, nested: ownMount}
	switch kind {
	case "same-namespaces":
	case "nested-same":
		r.Nested = true
	case "other-map":
		s.nested = nestedOwnNet
	default:
		b.t.Fatalf("netns: ForgedRoleChild(%q): unknown kind", kind)
	}
	s.forged = r.encode()
	return b.spawn(s)
}

// MadeFromForgedMarker reports a bed whose marker did not come from a parent's start path: a
// real parent always records what its own check found (5.4.1), ForgedMarkerChild records nothing.
func MadeFromForgedMarker(b *Bed) bool { return len(b.m.Parent) == 0 }

// ParentWasRoot reports a bed whose parent was uid 0 of its user namespace: never a bed of the
// test process itself (which refuses uid 0, KF-0001), so a bed nested in a NestedRoot role.
func ParentWasRoot(b *Bed) bool { return b.m.UID == 0 }

// EndLeftovers ends every process still under the bed, as Bed.close does, and returns their ids.
func (b *Bed) EndLeftovers() ([]int, error) {
	ended, err := b.endLeftovers()
	pids := make([]int, len(ended))
	for i, p := range ended {
		pids[i] = p.PID
	}
	return pids, err
}

// fakeModules is a recorded /proc/modules and modules.builtin.
type fakeModules struct{ l, b string }

func (f fakeModules) loaded() (string, error)  { return f.l, nil }
func (f fakeModules) builtin() (string, error) { return f.b, nil }

// WithModules is a view of the bed that checks link kinds against the recorded files, as box
// mode does, and fails or ends the test through t.
func (b *Bed) WithModules(t testing.TB, loaded, builtin string) *Bed {
	return &Bed{t: t, cfg: b.cfg, m: b.m, main: b.main, nodes: b.nodes, cables: 200,
		mods: fakeModules{loaded, builtin}, allowLoad: false}
}

// RT is the node's rtnetlink socket, for the isolation test's refused moves. It is not part of
// the package's API: a raw socket would bypass the builders' module check (box mode, 5.4.7).
func (n *Node) RT() *nl.Conn { return n.rt }

// WriteSysctl writes a net/ or user/ sysctl of the calling thread's namespaces.
func WriteSysctl(path, value string) error { return writeSysctl(path, value) }
