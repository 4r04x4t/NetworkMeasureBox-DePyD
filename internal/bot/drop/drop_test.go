package drop

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeSys is a process as the kernel keeps it, with the faults a test plants.
type fakeSys struct {
	uid, euid, gid, egid int
	groups               []int
	caps                 string // the hexadecimal mask of every capability set
	nnp, seccomp         string
	calls                []string
	// planted faults
	keepGroups, keepGID, keepEUID, rootBack, statusFails bool
	failStep                                             string
}

func rootSys() *fakeSys {
	return &fakeSys{groups: []int{0, 10}, caps: "000001ffffffffff", nnp: "0", seccomp: "0"}
}

func (f *fakeSys) fail(step string) error {
	f.calls = append(f.calls, step)
	if f.failStep == step {
		return errors.New("planted")
	}
	return nil
}

func (f *fakeSys) Setgroups(g []int) error {
	if err := f.fail("setgroups"); err != nil || f.euid != 0 {
		return errors.Join(err, errors.New("EPERM"))
	}
	if !f.keepGroups {
		f.groups = slices.Clone(g)
	}
	return nil
}

func (f *fakeSys) Setgid(g int) error {
	if err := f.fail("setgid"); err != nil || (f.euid != 0 && g != f.gid) {
		return errors.Join(err, errors.New("EPERM"))
	}
	if !f.keepGID {
		f.gid, f.egid = g, g
	}
	return nil
}

func (f *fakeSys) Setuid(u int) error {
	if err := f.fail("setuid"); err != nil {
		return err
	}
	if f.euid != 0 && u != f.uid && !f.rootBack {
		return errors.New("EPERM")
	}
	f.uid = u
	if !f.keepEUID {
		f.euid = u
	}
	if u != 0 && !f.keepEUID {
		f.caps = "0000000000000000"
	}
	return nil
}

func (f *fakeSys) Getuid() int               { return f.uid }
func (f *fakeSys) Geteuid() int              { return f.euid }
func (f *fakeSys) Getgid() int               { return f.gid }
func (f *fakeSys) Getegid() int              { return f.egid }
func (f *fakeSys) Getgroups() ([]int, error) { return slices.Clone(f.groups), nil }

func (f *fakeSys) Status() ([]byte, error) {
	if f.statusFails {
		return nil, errors.New("planted")
	}
	return fmt.Appendf(nil, "Name:\tnmb-bot\nUid:\t%d\t%d\t%d\t%d\nCapInh:\t0000000000000000\nCapPrm:\t%s\nCapEff:\t%s\nCapBnd:\t000001ffffffffff\nCapAmb:\t0000000000000000\nNoNewPrivs:\t%s\nSeccomp:\t%s\n",
		f.uid, f.euid, f.euid, f.euid, f.caps, f.caps, f.nnp, f.seccomp), nil
}

var bot = Identity{UID: 373, GID: 373, Groups: []int{372}}

// B-R13, attack test 5: a drop is complete (uid, gids, groups, no capability, root cannot be
// had back), in the order groups, gid, uid.
func TestDropIsComplete(t *testing.T) {
	sys := rootSys()
	p, err := Drop(sys, bot)
	if err != nil {
		t.Fatalf("a clean drop: %v", err)
	}
	if err := p.Check(sys); err != nil {
		t.Fatalf("the proof of a clean drop: %v", err)
	}
	if got := fmt.Sprint(sys.calls[:3]); got != "[setgroups setgid setuid]" {
		t.Errorf("order %s", got)
	}
	if got := fmt.Sprint(sys.uid, sys.euid, sys.gid, sys.egid, sys.groups); got != "373 373 373 373 [372]" {
		t.Errorf("ids after the drop: %s", got)
	}
}

// B-R13, attack test 5: every planted fault of a drop is refused and gives no proof.
func TestDropFaultsAreRefused(t *testing.T) {
	faults := map[string]struct {
		plant func(*fakeSys)
		want  error
	}{
		"setgroups fails":         {func(f *fakeSys) { f.failStep = "setgroups" }, ErrSet},
		"setgid fails":            {func(f *fakeSys) { f.failStep = "setgid" }, ErrSet},
		"setuid fails":            {func(f *fakeSys) { f.failStep = "setuid" }, ErrSet},
		"the groups stay":         {func(f *fakeSys) { f.keepGroups = true }, ErrIncorrect},
		"the gid stays":           {func(f *fakeSys) { f.keepGID = true }, ErrIncorrect},
		"the effective uid stays": {func(f *fakeSys) { f.keepEUID = true }, ErrIncorrect},
		"root can be had back":    {func(f *fakeSys) { f.rootBack = true }, ErrRegained},
		"the status is not read":  {func(f *fakeSys) { f.statusFails = true }, ErrCaps},
		"not started as root":     {func(f *fakeSys) { f.uid, f.euid = 1000, 1000 }, ErrNotRoot},
	}
	for name, c := range faults {
		sys := rootSys()
		c.plant(sys)
		p, err := Drop(sys, bot)
		if !errors.Is(err, c.want) || p != (Proof{}) {
			t.Errorf("%s: %v, want %v; proof %+v", name, err, c.want, p)
		}
		if p.Check(sys) == nil {
			t.Errorf("%s: the proof passes", name)
		}
	}
	// a capability left after the uid change
	if _, err := Drop(&capsStay{fakeSys: rootSys()}, bot); !errors.Is(err, ErrCaps) {
		t.Errorf("a capability left: %v", err)
	}
	for _, id := range []Identity{{}, {UID: 0, GID: 373}, {UID: 373, GID: 0}, {UID: 373, GID: 373, Groups: []int{372, 0}}, {UID: -1, GID: 1}} {
		sys := rootSys()
		if _, err := Drop(sys, id); !errors.Is(err, ErrIdentity) || len(sys.calls) != 0 {
			t.Errorf("identity %+v: %v after %v", id, err, sys.calls)
		}
	}
}

// capsStay keeps one capability over the uid change.
type capsStay struct{ *fakeSys }

func (c *capsStay) Status() ([]byte, error) {
	c.caps = "0000000000001000"
	return c.fakeSys.Status()
}

// B-R13: the proof is refused as the zero value, for another uid and for root.
func TestProofCheck(t *testing.T) {
	sys := rootSys()
	if (Proof{}).Check(sys) == nil {
		t.Error("the zero proof passes as root")
	}
	p, err := Drop(sys, bot)
	if err != nil {
		t.Fatal(err)
	}
	if p.Check(sys) != nil {
		t.Error("the proof of a drop is refused")
	}
	if (Proof{}).Check(sys) == nil {
		t.Error("the zero proof passes after a drop")
	}
	sys.uid, sys.euid = 0, 0
	if !errors.Is(p.Check(sys), ErrNoProof) {
		t.Error("the proof passes for a process that is root")
	}
	sys.uid, sys.euid = 373, 0
	if p.Check(sys) == nil {
		t.Error("the proof passes with an effective uid 0")
	}
	sys.euid, sys.statusFails = 373, true
	if p.Check(sys) == nil {
		t.Error("the proof passes without the status text")
	}
	// the check makes no id call: the filter that is on by then refuses them
	sys.statusFails, sys.calls = false, nil
	if err := p.Check(&noIDCalls{fakeSys: sys, t: t}); err != nil {
		t.Errorf("the proof of a dropped process: %v", err)
	}
}

// noIDCalls fails the test when an id call is made.
type noIDCalls struct {
	*fakeSys
	t *testing.T
}

func (n *noIDCalls) Getuid() int {
	n.t.Error("getuid called")
	return 0
}

func (n *noIDCalls) Geteuid() int {
	n.t.Error("geteuid called")
	return 0
}

// B-R13: after the filter the kernel must say NoNewPrivs 1 and Seccomp 2.
func TestSandboxed(t *testing.T) {
	sys := rootSys()
	for _, c := range []struct {
		nnp, sec string
		ok       bool
	}{{"1", "2", true}, {"0", "2", false}, {"1", "0", false}, {"1", "1", false}, {"", "2", false}, {"11", "2", false}} {
		sys.nnp, sys.seccomp = c.nnp, c.sec
		if err := Sandboxed(sys); (err == nil) != c.ok {
			t.Errorf("NoNewPrivs %q Seccomp %q: %v", c.nnp, c.sec, err)
		}
	}
	sys.statusFails = true
	if Sandboxed(sys) == nil {
		t.Error("an unreadable status passes")
	}
	if _, ok := field([]byte("CapEffX:\t0\n"), "CapEff"); ok {
		t.Error("a longer name is taken for the field")
	}
	if allZero(nil) || allZero([]byte("0g")) || !allZero([]byte("0000")) {
		t.Error("allZero")
	}
}

// The real calls, as two real users of one kernel (the namespace tier, PC only): the bed's uid
// 0 becomes uid 1 with gid 1 and the one extra group 2, and the kernel then refuses root.
func TestDropWithRealUsers(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		res := b.Node("box").Child("drop") // a child of the bed is its uid 0
		// the role ends as uid 1 and so cannot remove the test folders its own start made as
		// uid 0 (the bed, which is uid 0, removes them): its exit code is not asked
		if res.Err != nil || string(res.Data) != "dropped uid=1 gid=1 groups=[2] root=refused" {
			t.Fatalf("the drop as a real user: %q (exit %d, %v)\n%s", res.Data, res.ExitCode, res.Err, res.Output)
		}
	}, netns.Users(3), netns.Role("drop", func(t testing.TB) []byte { return dropRole(t) }))
}

// dropRole runs Drop with the real system as the bed's root.
func dropRole(t testing.TB) []byte {
	sys := System()
	if (Proof{}).Check(sys) == nil {
		t.Fatal("the zero proof passes")
	}
	p, err := Drop(sys, Identity{UID: 1, GID: 1, Groups: []int{2}})
	if err != nil {
		return []byte("refused: " + err.Error())
	}
	if err := p.Check(sys); err != nil {
		return []byte("proof refused: " + err.Error())
	}
	groups, _ := sys.Getgroups()
	root := "refused"
	if sys.Setuid(0) == nil {
		root = "regained"
	}
	return fmt.Appendf(nil, "dropped uid=%d gid=%d groups=%v root=%s", sys.Getuid(), sys.Getgid(), groups, root)
}
