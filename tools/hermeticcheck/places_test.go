package main

import "testing"

// Review round 3, blocking 1: the netnsmain rule holds in every folder of the module (F-04d 4.16
// puts the backends under platform/linux/), not only under internal/ and cmd/: TestMain with other
// work, a missing TestMain, and host.Main of anything but TestMain's own parameter are refused.
func TestFlagsNetnsMainModuleWide(t *testing.T) {
	for file, marker := range map[string]string{
		"platform/linux/rtnl/rtnl_test.go":   "func TestMain",
		"platform/linux/addr/addr_test.go":   "package addr",
		"platform/linux/route/route_test.go": "host.Main(wrap(m))",
	} {
		if !has(t, file, RuleNetnsMain, marker) {
			t.Errorf("%s: no netnsmain finding at %q", file, marker)
		}
	}
	for _, p := range Allowed() {
		if contains(p.Rules, RuleNetnsMain) {
			t.Errorf("allowed place %s relaxes netnsmain; run N has no exception", p.Dir)
		}
	}
}

// Review round 3 (minor): 5.8 names one call for the clock's tests (time.Now for one elapsed-time
// bound) and one for the tier's (time.Sleep in the hung-test case); every other real-clock call in
// those test files is refused.
func TestAllowedPlaceRelaxesOneCall(t *testing.T) {
	if !has(t, "internal/testbed/clock/clock_test.go", RuleRealClock, "time.Sleep") ||
		has(t, "internal/testbed/clock/clock_test.go", RuleRealClock, "time.Now") {
		t.Fatal("clock tests: only time.Now and time.Since are allowed")
	}
	if !has(t, "internal/testbed/tier/tier_test.go", RuleRealClock, "time.Now") ||
		has(t, "internal/testbed/tier/tier_test.go", RuleRealClock, "time.Sleep") {
		t.Fatal("tier tests: only time.Sleep is allowed")
	}
	if validatePlaces([]Place{{Dir: "x", Kind: KindTest, Reason: "r", Rules: []string{RuleRealClock + ":Now"}}}) == nil {
		t.Fatal("a call without its package accepted")
	}
}

// O-F04-386, O-F04-452 (T-IF-1's exec half): os/exec in product code only in F-04's runner
// (platform/linux/exec), and in the test bed's allowed places; anywhere else in the product it
// is refused.
func TestExecOnlyInRunnerAndBed(t *testing.T) {
	if !has(t, "platform/linux/sup/sup.go", RuleExec, `"os/exec"`) {
		t.Fatal("os/exec in the Supervisor not flagged")
	}
	for _, f := range findings(t) {
		if f.File == "platform/linux/exec/exec.go" || f.File == "internal/testbed/host/reexec.go" {
			t.Errorf("an allowed place flagged: %+v", f)
		}
	}
}
