// Package netns is the namespace tier of the test bed (brief F-06 5.4): every test runs in user,
// network and mount namespaces of its own, made by re-executing the test binary, with nodes
// joined by virtual cables, bridges, addresses, routes, impairments and byte counters, all made
// by netlink from inside the namespaces, without root and without any host tool except the
// shadow suite's newuidmap and newgidmap for beds with several users.
//
// A test of this tier is exactly
//
//	func TestX(t *testing.T) {
//		tier.Need(t, tier.Netns)
//		netns.Run(t, func(b *netns.Bed) { ... })
//	}
//
// (hermeticcheck refuses anything else at its top level): in run N the parent process runs
// only the test bed's own code, and everything the test does happens in its bed.
//
// The isolation is the bed's own and is proved by its tests, not assumed: the child refuses to
// work unless its user and network namespaces differ from the parent's, its network namespace
// belongs to its own user namespace, and its uid_map is the bed's map, never the initial
// namespace's (5.4.1 "Fail closed"). The parent refuses to start as real root (KF-0001).
package netns

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/testbed/tier"
)

// RoleFunc is the body of a role child (Bed.AsUser, Bed.InTimeNS, Node.Child): it runs in a
// child process inside the bed, and what it returns reaches the bed as ChildResult.Data.
type RoleFunc func(t testing.TB) []byte

// config is what the options of Run set.
type config struct {
	users  int
	roles  map[string]RoleFunc
	noICMP bool
	err    error
}

// Option changes a bed.
type Option func(*config)

// Users gives the bed n users: uid and gid 0 map to the caller, 1..n-1 to the caller's
// subordinate range through newuidmap and newgidmap (F-04c T-IPC-2). n is 2 to 65537.
func Users(n int) Option {
	return func(c *config) {
		if n < 2 || n > maxSubordinate+1 {
			c.err = fmt.Errorf("netns.Users(%d): n must be 2 to %d", n, maxSubordinate+1)
			return
		}
		c.users = n
	}
}

// Role names a function a child process of the bed can run (AsUser, InTimeNS, Node.Child).
func Role(name string, fn RoleFunc) Option {
	return func(c *config) {
		if !regexp.MustCompile(rolePattern).MatchString(name) || fn == nil {
			c.err = fmt.Errorf("netns.Role(%q): the name must match %s and the function exist", name, rolePattern)
			return
		}
		if c.roles == nil {
			c.roles = map[string]RoleFunc{}
		}
		if _, dup := c.roles[name]; dup {
			c.err = fmt.Errorf("netns.Role(%q) given twice", name)
			return
		}
		c.roles[name] = fn
	}
}

// NoUnprivICMP keeps datagram ("unprivileged") ICMP sockets off in every node, as a fresh
// namespace has them, for tests of that path (5.4.2).
func NoUnprivICMP() Option { return func(c *config) { c.noICMP = true } }

func newConfig(opts []Option) (config, error) {
	var c config
	for _, o := range opts {
		o(&c)
		if c.err != nil {
			return config{}, c.err
		}
	}
	return c, nil
}

// key is the options as they must agree between parent and child.
func (c config) key() string {
	k := "u" + strconv.Itoa(c.users)
	if c.noICMP {
		k += ",noicmp"
	}
	return k
}

// Run runs fn in a bed of its own. In the test process it re-executes the test binary into new
// user, network and mount namespaces and reports the child's result as the test's; inside that
// child it builds the bed and calls fn. A bed that cannot be made for a reason of 5.4.1 point 4
// ends the test as not run, with that reason, never as a run with one user.
func Run(t testing.TB, fn func(b *Bed), opts ...Option) {
	t.Helper()
	run(t, fn, opts, entry{realUID: os.Getuid, start: startPath})
}

// entry is what Run takes from the test process outside a bed: its real uid, and the start of
// a bed after the real-root refusal. Run passes the real ones; TestRefusesRealRoot passes a
// faked uid 0 and a start that records whether it was reached.
type entry struct {
	realUID func() int
	start   func(testing.TB, config)
}

// run is Run with its entry: the options, then the side of the bed this process is.
func run(t testing.TB, fn func(b *Bed), opts []Option, e entry) {
	t.Helper()
	cfg, err := newConfig(opts)
	if err != nil {
		t.Fatalf("%v", err)
		return
	}
	if v, ok := os.LookupEnv(envRole); ok {
		runRole(t, cfg, v)
		return
	}
	if v, ok := os.LookupEnv(envMarker); ok {
		runChild(t, cfg, v, fn)
		return
	}
	runParent(t, cfg, e)
}

// runParent is the test process's side: refuse real root before anything else (KF-0001), then
// the start path.
func runParent(t testing.TB, cfg config, e entry) {
	t.Helper()
	if err := refuseRealRoot(e.realUID()); err != nil {
		t.Fatalf("%v", err)
		return
	}
	e.start(t, cfg)
}

// startPath is everything of the parent's side after the real-root refusal.
func startPath(t testing.TB, cfg config) {
	t.Helper()
	m, err := parentMarker(t, cfg)
	if err != nil {
		t.Fatalf("%v", err)
		return
	}
	var plan usersPlan
	if cfg.users > 0 {
		var nr notRun
		if plan, nr = planUsers(realSys{}, m.UID, cfg.users); nr.Reason != "" {
			tier.NotRun(t, tier.TierNetns, "users", nr.Reason, nr.Detail)
			return
		}
		m.Stage, m.SubUID, m.SubGID = 1, plan.sub, plan.subg
	}
	// The marker alone is never trusted: this process, which is not in a bed, must fail the
	// child's own check with that very marker (5.4.1; TestMarkerAloneNotTrusted).
	if m.Parent = childFindings(m, realProc{}); len(m.Parent) == 0 {
		t.Fatalf("netns: refused: the test process already passes the bed's own check (is it inside a bed?)")
		return
	}
	reportChild(t, startBed(t, m, plan))
}

// parentMarker fills the marker with the parent's ids and namespaces.
func parentMarker(t testing.TB, cfg config) (marker, error) {
	if !regexp.MustCompile(testNamePattern).MatchString(t.Name()) {
		return marker{}, fmt.Errorf("netns.Run: %q is not a top-level test name of the form %s", t.Name(), testNamePattern)
	}
	user, err := realProc{}.ns("user")
	if err != nil {
		return marker{}, err
	}
	net, err := realProc{}.ns("net")
	if err != nil {
		return marker{}, err
	}
	uid, gid := os.Getuid(), os.Getgid()
	if uid < 0 || gid < 0 {
		return marker{}, fmt.Errorf("netns: no real uid or gid")
	}
	return marker{Test: t.Name(), UID: uint32(uid), GID: uint32(gid), PID: os.Getpid(), UserNS: user, NetNS: net, // #nosec G115 -- checked not negative
		Users: cfg.users > 0, Opts: cfg.key(), Tmp: "/"}, nil
}

// childLine finds the child's NMB-NOT-RUN line for the test.
func childNotRun(out []byte, test string) (notRun, string, bool) {
	re := regexp.MustCompile(tier.MarkNotRun + ` tier=\S+ feature=(\S+) test=` + regexp.QuoteMeta(test) + ` reason=(\S+) detail=("(?:[^"\\]|\\.)*")`)
	m := re.FindSubmatch(out)
	if m == nil {
		return notRun{}, "", false
	}
	detail, err := strconv.Unquote(string(m[3]))
	if err != nil {
		return notRun{}, "", false
	}
	for _, r := range tier.Reasons() {
		if string(r) == string(m[2]) {
			return notRun{Reason: r, Detail: detail}, string(m[1]), true
		}
	}
	return notRun{}, "", false
}

// markBedRan is the line the bed's child prints after the test's function returned (runChild):
// a child that passed without it never ran the function, and is not a pass.
const markBedRan = "NMB-BED-RAN"

// ranLine is the bed's line for the test, as t.Logf prints it in -test.v output.
func ranLine(test string) string { return ": " + markBedRan + " test=" + test + "\n" }

// relay makes the child's output safe to log in the parent: every line is prefixed, so neither
// test2json nor tier.Report reads the child's result or marker lines as the parent's, and no
// parent reads the child's bed line as its own.
func relay(out []byte) string {
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, l := range lines {
		l = strings.ReplaceAll(l, tier.MarkNotRun, "child-not-run")
		l = strings.ReplaceAll(l, markBedRan, "child-bed-ran")
		lines[i] = "bed| " + strings.ReplaceAll(l, tier.MarkTier, "child-tier")
	}
	return strings.Join(lines, "\n")
}

// subtestNotRun finds the subtests of the test that the child skipped. With their NMB-NOT-RUN
// lines the first one is the answer (a part of the test did not run, so the test did not pass:
// brief 5.7.3); a skipped subtest without one is a silent skip (ok false, sub its name).
func subtestNotRun(out []byte, test string) (nr notRun, feature, sub string, ok bool) {
	re := regexp.MustCompile(`--- SKIP: (` + regexp.QuoteMeta(test) + `/\S+) \(`)
	for _, m := range re.FindAllSubmatch(out, -1) {
		n, f, found := childNotRun(out, string(m[1]))
		if !found {
			return notRun{}, "", string(m[1]), false
		}
		if !ok {
			nr, feature, sub, ok = n, f, string(m[1]), true
		}
	}
	return nr, feature, sub, ok
}

// reportChild turns the child's end into the test's result.
func reportChild(t testing.TB, r bedResult) {
	t.Helper()
	name := t.Name()
	switch {
	case r.notRun.Reason != "":
		tier.NotRun(t, tier.TierNetns, r.feature, r.notRun.Reason, r.notRun.Detail)
	case r.err != nil:
		t.Fatalf("netns: the bed of %s: %v\n%s", name, r.err, relay(r.out))
	case r.exit != 0:
		t.Fatalf("netns: the bed of %s failed (exit %d):\n%s", name, r.exit, relay(r.out))
	case strings.Contains(string(r.out), "--- SKIP: "+name+" ("):
		// Only a skipped child is "not run"; a NMB-NOT-RUN line in the output of a child that
		// passed (a recorder's log) is not its result.
		nr, feature, ok := childNotRun(r.out, name)
		if !ok {
			t.Fatalf("netns: the bed of %s skipped without a not-run line:\n%s", name, relay(r.out))
		}
		t.Log(relay(r.out))
		tier.NotRun(t, tier.TierNetns, feature, nr.Reason, nr.Detail)
	case strings.Contains(string(r.out), "--- PASS: "+name+" ("):
		reportPassed(t, r.out)
	default:
		t.Fatalf("netns: the bed of %s ended without its test passing:\n%s", name, relay(r.out))
	}
}

// reportPassed: a child whose test passed passes only if it ran the test's function, and only if
// none of its subtests skipped; a subtest that ended not run makes the test not run with that
// subtest's reason.
func reportPassed(t testing.TB, out []byte) {
	t.Helper()
	name := t.Name()
	if !strings.Contains(string(out), ranLine(name)) {
		t.Fatalf("netns: the bed of %s passed without running the test's function (no %s line):\n%s", name, markBedRan, relay(out))
		return
	}
	nr, feature, sub, ok := subtestNotRun(out, name)
	switch {
	case ok:
		t.Log(relay(out))
		tier.NotRun(t, tier.TierNetns, feature, nr.Reason, "subtest "+sub+": "+nr.Detail)
	case sub != "":
		t.Fatalf("netns: the subtest %s skipped in the bed without a not-run line:\n%s", sub, relay(out))
	default:
		t.Log(relay(out))
	}
}
