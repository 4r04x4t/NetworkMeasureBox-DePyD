package main

import (
	"fmt"
	"slices"
	"strings"
)

// Kind of file an allowed place covers.
const (
	KindProduct = "non-test"
	KindTest    = "test"
	KindBoth    = "both"
)

// Place is one allowed place: a package folder (or a folder and everything below it, written
// "dir/..."), the kind of file, the rules it relaxes and why (5.8). There is no blanket exemption.
// A rule written "rule:pkg.Name" is relaxed for that one call only.
type Place struct {
	Dir    string
	Kind   string
	Rules  []string
	Reason string
}

// Allowed lists the allowed places (brief F-06 5.8, and the entries F-06a adds with their reasons).
func Allowed() []Place {
	return []Place{
		{"internal/testbed/clock", KindProduct, []string{RuleRealClock}, "BlockUntilWaiters waits in real time, bounded by its limit (5.1.2)"},
		{"internal/testbed/tier", KindProduct, []string{RuleRealClock, RuleGetenv}, "RealDeadline fails a hung test; reading NMB_TESTBED_TIERS and NMB_TESTBED_ON_BOX is its job (5.7.2)"},
		{"internal/testbed/host", KindProduct, []string{RuleExec, RuleGetenv}, "Main, Guard and ReExec set and check HOME, TMPDIR, GOTMPDIR, XDG_* and the role variable, and re-execute the test binary only (5.2.2, 5.2.6)"},
		{"internal/testbed/netns", KindProduct, []string{RuleExec, RuleGetenv}, "making and checking the bed: re-exec of the test binary, newuidmap/newgidmap by absolute path, its marker and NMB_TESTBED_ALLOW_MODULE_LOAD (5.4.1, 5.4.7; part F-06b)"},
		{"internal/testbed/guest", KindProduct, []string{RuleExec, RuleRealClock, RuleGetenv}, "one real guest with its lock, memory check, limits and knobs (5.6; part F-06c)"},
		{"internal/testbed/fakesys", KindBoth, []string{RuleAbsPath}, "absolute /proc, /sys, /dev and /etc strings are names inside fixture trees; nothing is opened on the host (5.2.4)"},
		{"tools/guestrun", KindBoth, []string{RuleExec, RuleRealClock, RuleGetenv}, "the command-line guest runner for the gate and for people, as internal/testbed/guest (part F-06c)"},
		{"tools/clockjump", KindProduct, []string{RuleRealClock}, "measuring the real clocks is its whole purpose (5.1.5)"},
		{"tools/hermeticcheck", KindProduct, nil, "listed so that the list is complete; it reads source only"},
		{"tools/hermeticcheck", KindTest, []string{RuleAbsPath, RuleLiteral}, "its tests name the machine paths and addresses of its test data as markers of the lines they look up; nothing is opened or dialled"},
		{"internal/clock", KindProduct, []string{RuleRealClock}, "C-05's clock implementation: the one product place that reads the real clock"},
		{"internal/clock", KindTest, []string{RuleManualSource}, "C-05's own tests may build a ManualSource (F-04d 4.9.5)"},
		{"internal/testbed/...", KindBoth, []string{RuleManualSource}, "FakeClock takes its Mono values from clock.NewManualSource (F-04d 4.9.5, O-F04-453)"},
		{"platform/linux/exec", KindProduct, []string{RuleExec}, "F-04's command runner: the one product place that runs tools (F-04d 4.0.6)"},
		{"tools/depcheck", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"tools/depcheck", KindTest, []string{RuleLiteral}, "its table tests carry the project addresses of real dependencies (go.dev, git-scm.com) as data of the DEPENDENCIES.md rows they parse; nothing is fetched or dialled"},
		{"tools/privscan", KindBoth, append(f00Rules(), RuleLiteral, RuleBareSkip), "F-00's tool, written before the test bed and checked by F-00's own gate; the privacy scanner's tests need addresses and MACs that are not reserved, and skip the history case without git"},
		{"tools/cleancode", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"tools/gosecvet", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"internal/testbed/netns", KindTest, []string{RuleAbsPath}, "the isolation tests must read /proc/self/ns/*, /proc/<pid>/ns/*, /proc/self/uid_map, /proc/net/route, /proc/net/ipv6_route and /sys/class/net of the bed and its parent"},
		{"internal/testbed/clock", KindTest, []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Since"}, "TestNoRealSleep proves that 100 virtual hours take under 1 s of real time: one real reading before and after; no other real-clock call"},
		{"internal/testbed/tier", KindTest, []string{RuleRealClock + ":time.Sleep"}, "TestRealDeadlineFailsHungTest needs a test that really hangs, bounded by the 200 ms deadline under test; no other real-clock call"},
		{"internal/testbed/guest", KindTest, []string{RuleAbsPath}, "TestBoot* check that QEMU's /proc/<pid>/fd holds the lock file (5.6.1)"},
		{"internal/testbed/host", KindTest, []string{RuleGetenv}, "the environment guard's own test must see whether the process still has a variable (TestEnvClearsAndRefusesUnsetReads)"},
		{"cmd/nmbd", KindTest, []string{RuleGetenv}, "F-00's TestHelpChangesNothing (F00-R09) compares the whole environment before and after --help with os.Environ; it checks that nothing changed and depends on no value"},
		{"internal/testbed/reserved", KindTest, []string{RuleLiteral}, "the negative cases of the reserved-value checks are addresses and MACs that are not reserved, by design"},
	}
}

// f00Rules are the rules F-00's tools are not held to.
func f00Rules() []string {
	return []string{RuleExec, RuleRealClock, RuleGetenv, RuleAbsPath, RuleTestMain}
}

// relaxedFor returns the rules relaxed for a file of the package folder dir.
func relaxedFor(dir string, test bool) []string {
	var out []string
	for _, p := range Allowed() {
		if !p.covers(dir, test) {
			continue
		}
		out = append(out, p.Rules...)
	}
	return out
}

func (p Place) covers(dir string, test bool) bool {
	switch {
	case p.Kind == KindProduct && test, p.Kind == KindTest && !test:
		return false
	}
	if base, ok := strings.CutSuffix(p.Dir, "/..."); ok {
		return dir == base || strings.HasPrefix(dir, base+"/")
	}
	return dir == p.Dir
}

// validatePlaces checks the list: a reason and a known kind for every entry, known rules only.
func validatePlaces(places []Place) error {
	for _, p := range places {
		if strings.TrimSpace(p.Reason) == "" {
			return fmt.Errorf("allowed place %s has no reason", p.Dir)
		}
		if p.Kind != KindProduct && p.Kind != KindTest && p.Kind != KindBoth {
			return fmt.Errorf("allowed place %s: unknown kind %q", p.Dir, p.Kind)
		}
		for _, r := range p.Rules {
			rule, call, one := strings.Cut(r, ":")
			if !slices.Contains(Rules(), rule) || (one && !strings.Contains(call, ".")) {
				return fmt.Errorf("allowed place %s relaxes the unknown rule %q", p.Dir, r)
			}
		}
	}
	return nil
}

// printAllowed writes the list for the verifier (-allowed).
func printAllowed(places []Place) string {
	var b strings.Builder
	for _, p := range places {
		rules := strings.Join(p.Rules, ",")
		if rules == "" {
			rules = "none"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", p.Dir, p.Kind, rules, p.Reason)
	}
	return b.String()
}
