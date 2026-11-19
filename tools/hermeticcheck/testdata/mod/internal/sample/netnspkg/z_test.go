package netnspkg

import (
	"net"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { // want:netnsmain
	setup()
	host.Main(m)
}

func setup() {}

func TestGood(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}

func TestBad(t *testing.T) { // want:netnsshape
	tier.Need(t, tier.Netns, tier.Feature("users"))
	x := 1
	netns.Run(t, func(tb *netns.Bed) { _ = x }) // want:netnsshape
}

// The options the shape allows: literals and function literals only.
func TestGoodOptions(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(tb *netns.Bed) {}, netns.Users(2), netns.Role("client", func(t testing.TB) []byte { return nil }),
		netns.NoUnprivICMP())
}

func hostView() netns.Option {
	_, _ = net.Interfaces()
	return netns.NoUnprivICMP()
}

func users() int { return 2 }

var bedFn = func(tb *netns.Bed) {}

func hostT(t *testing.T) *testing.T {
	_, _ = net.Interfaces()
	return t
}

func roleName() string {
	_, _ = net.Interfaces()
	return "x"
}

func roleFn(t testing.TB) []byte { return nil }

func mkRole() netns.RoleFunc {
	_, _ = net.Interfaces()
	return roleFn
}

// Arguments of netns.Run run in the host's namespaces before the bed exists. Each check of
// runArgAllowed has a test of its own here, with one rejected argument on a line of its own and
// every other argument allowed, so that a checker without any one of the checks leaves exactly
// that line unflagged (F-06b narrow round 2026-11-18). The lines marked "does not compile" have a
// wrong number of arguments: the checker reads no types, so it holds the count itself.
func TestArgNotT(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(hostT(t), func(tb *netns.Bed) {}) // want:netnsshape
}

func TestArgFnNotLiteral(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, bedFn) // want:netnsshape
}

func TestArgHostCall(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, hostView()) // want:netnsshape
}

func TestArgCalledLiteral(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, func() netns.Option { return netns.NoUnprivICMP() }()) // want:netnsshape
}

func TestArgUsersNotLiteral(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Users(users())) // want:netnsshape
}

func TestArgUsersCount(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Users(2, users())) // want:netnsshape (does not compile)
}

func TestArgRoleNameNotLiteral(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Role(roleName(), func(t testing.TB) []byte { return nil })) // want:netnsshape
}

func TestArgRoleBodyNotLiteral(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Role("x", roleFn)) // want:netnsshape
}

func TestArgRoleBodyCall(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Role("x", mkRole())) // want:netnsshape
}

func TestArgRoleCount(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.Role("x", func(t testing.TB) []byte { return nil }, hostView())) // want:netnsshape (does not compile)
}

func TestArgNoUnprivICMPCount(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {}, netns.NoUnprivICMP(hostView())) // want:netnsshape (does not compile)
}

func TestNeedArgumentOnHost(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature(feature())) // want:tierneed
	netns.Run(t, func(tb *netns.Bed) {})
}

func feature() string { return "box" }

// A declaration that -list-tier cannot see: in a helper, after another statement, in a subtest.
func needNetns(t *testing.T) { tier.Need(t, tier.Netns) } // want:tierneed

func TestNeedInHelper(t *testing.T) {
	needNetns(t)
	netns.Run(t, func(tb *netns.Bed) {}) // want:netnsshape
}

func TestNeedInSubtest(t *testing.T) {
	t.Run("bed", func(t *testing.T) {
		tier.Need(t, tier.Netns)             // want:tierneed
		netns.Run(t, func(tb *netns.Bed) {}) // want:netnsshape
	})
}
