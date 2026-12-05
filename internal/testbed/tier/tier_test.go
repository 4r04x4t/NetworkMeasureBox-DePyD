package tier

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// runNeed runs Need with a recorder and returns its log lines, whether it skipped and whether
// it failed.
func runNeed(t *testing.T, reqs ...Req) (logs []string, skipped, failed bool) {
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { Need(tb, reqs...) })
	return rec.Logs(), rec.Skipped(), rec.Failed()
}

func TestNeedSkipsWithRecordedReason(t *testing.T) {
	t.Setenv(EnvTiers, "unit")
	logs, skipped, failed := runNeed(t, Netns)
	if !skipped || failed || len(logs) != 1 {
		t.Fatalf("skipped %v failed %v logs %v", skipped, failed, logs)
	}
	want := "NMB-NOT-RUN tier=netns feature=- test=" + t.Name() + " reason=tier-not-in-run"
	if !strings.HasPrefix(logs[0], want) {
		t.Fatalf("line %q, want prefix %q", logs[0], want)
	}
}

func TestNeedPrintsTierLine(t *testing.T) {
	t.Setenv(EnvTiers, "unit,netns")
	logs, skipped, _ := runNeed(t, Netns, Feature("users"))
	if skipped || len(logs) != 1 || !strings.HasPrefix(logs[0], "NMB-TIER netns test="+t.Name()+" features=users kernel=") {
		t.Fatalf("skipped %v logs %v", skipped, logs)
	}
}

func TestUnknownTierRefused(t *testing.T) {
	t.Setenv(EnvTiers, "unit")
	for _, reqs := range [][]Req{{Req("tier:cloud")}, {Feature("gpu")}, {Guest("../x")}, {Netns, Guest("debian-amd64")}, {Req("other")}} {
		if _, _, failed := runNeed(t, reqs...); !failed {
			t.Errorf("%v accepted", reqs)
		}
	}
	t.Setenv(EnvTiers, "unit,cloud")
	if _, _, failed := runNeed(t); !failed {
		t.Error("an unknown tier in the run variable was accepted")
	}
	t.Setenv(EnvTiers, "unit")
	t.Setenv(EnvOnBox, "yes")
	if _, _, failed := runNeed(t); !failed {
		t.Error("a box flag other than 1 was accepted")
	}
}

// In box mode only tests with the box feature run (5.4.7).
func TestBoxScopeRunsOnlyBoxFeature(t *testing.T) {
	t.Setenv(EnvTiers, "unit,netns")
	t.Setenv(EnvOnBox, "1")
	logs, skipped, _ := runNeed(t, Netns)
	if !skipped || !strings.Contains(logs[0], "reason=not-a-box-test") {
		t.Fatalf("a test without the box feature ran in box mode: %v", logs)
	}
	if _, skipped, _ := runNeed(t, Netns, Feature("box")); skipped {
		t.Fatal("a box test did not run in box mode")
	}
}

func TestEveryNotRunReasonDistinct(t *testing.T) {
	seen := map[Reason]bool{}
	var lines []string
	for _, r := range Reasons() {
		if seen[r] || strings.ContainsAny(string(r), " =\"") {
			t.Fatalf("reason %q repeated or not a code", r)
		}
		seen[r] = true
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { NotRun(tb, TierGuest, "kvm", r, "detail") })
		lines = append(lines, rec.Logs()...)
	}
	for i, l := range lines {
		row, ok := parseNotRun(l)
		if !ok || row.Reason != Reasons()[i] {
			t.Fatalf("line %q gives %+v", l, row)
		}
	}
}

func TestRealDeadlineFailsHungTest(t *testing.T) {
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		ctx := RealDeadline(tb, 200*time.Millisecond)
		<-ctx.Done()
	})
	if errs := rec.Errors(); len(errs) != 1 || !strings.Contains(errs[0], "test hung after 200ms") {
		t.Fatalf("failures %v", errs)
	}
	quick := host.NewRecorder(t)
	quick.Run(func(tb testing.TB) { _ = RealDeadline(tb, time.Hour) })
	if quick.Failed() {
		t.Fatal("a test that ended in time failed")
	}
}

// stream builds a go test -json stream.
func stream(t *testing.T, events ...event) *bytes.Buffer {
	var b bytes.Buffer
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	return &b
}

const pkg = "nmb/internal/sample"

func out(test, text string) event {
	return event{Action: "output", Package: pkg, Test: test, Output: text}
}
func res(test, action string) event {
	return event{Action: action, Package: pkg, Test: test}
}

func TestReportListsNotRun(t *testing.T) {
	s := stream(t,
		out("TestA", "    a_test.go:9: NMB-NOT-RUN tier=guest feature=kvm test=TestA reason=kvm-not-usable detail=\"TCG only\"\n"),
		res("TestA", "skip"),
		res("TestB", "pass"))
	sum, err := Report(s, TierUnit)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Rows) != 2 || sum.Rows[0].Result != "not-run" || sum.Rows[0].Reason != ReasonKVMNotUsable ||
		sum.Rows[0].Detail != "TCG only" || sum.Rows[1].Result != "pass" {
		t.Fatalf("rows %+v", sum.Rows)
	}
	var tsv bytes.Buffer
	if err := WriteTSV(&tsv, sum.Rows); err != nil || strings.Count(tsv.String(), "\n") != 3 {
		t.Fatalf("tsv %q %v", tsv.String(), err)
	}
}

// 5.7.3, a not-run test is never counted as passed: a passed test with a subtest that ended not
// run (its own NMB-NOT-RUN line) is a not-run row with that reason, named after the test, the
// subtest in the detail; a not-run line that a passed test only logged (a recorder's) is not;
// and a test that printed its NMB-TIER line before it ended not run keeps that line's profile and
// kernel (REQ-CT-0002).
func TestReportSubtestNotRunAndTierFacts(t *testing.T) {
	s := stream(t,
		out("TestSub/case", "        a_test.go:9: NMB-NOT-RUN tier=netns feature=- test=TestSub/case reason=tier-not-in-run detail=\"this run: unit\"\n"),
		res("TestSub/case", "skip"), res("TestSub/other", "pass"), res("TestSub", "pass"),
		out("TestLogged", "    r.go:1: NMB-NOT-RUN tier=netns feature=- test=TestLogged reason=module-not-loaded detail=\"d\"\n"),
		res("TestLogged", "pass"),
		out("TestKnob", "    a_test.go:3: NMB-TIER netns test=TestKnob kernel=6.18.0\n"),
		out("TestKnob", "    a_test.go:4: NMB-NOT-RUN tier=netns feature=- test=TestKnob reason=knob-unset detail=\"k\"\n"),
		res("TestKnob", "skip"))
	sum, err := Report(s, TierUnit)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{
		{Package: pkg, Test: "TestKnob", Tier: TierNetns, Result: "not-run", Reason: ReasonKnobUnset, Detail: "k", Feature: "-", Profile: TierNetns, Kernel: "6.18.0", Simulated: true},
		{Package: pkg, Test: "TestLogged", Tier: TierUnit, Result: "pass"},
		{Package: pkg, Test: "TestSub", Tier: TierNetns, Result: "not-run", Reason: ReasonTierNotInRun, Detail: "subtest TestSub/case: this run: unit", Feature: "-", Simulated: true},
	}
	if fmt.Sprint(sum.Rows) != fmt.Sprint(want) {
		t.Fatalf("rows\n%+v\nwant\n%+v", sum.Rows, want)
	}
}

// 5.4.1 (c): in the namespace run, a test that ran without its NMB-TIER line is a violation.
func TestReportFailsRunNTestWithoutTierLine(t *testing.T) {
	s := stream(t,
		out("TestIn", "    x.go:3: NMB-TIER netns test=TestIn kernel=6.18.0\n"),
		res("TestIn/sub", "pass"), res("TestIn", "pass"),
		res("TestOutside", "pass"))
	sum, err := Report(s, TierNetns)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Violations) != 1 || !strings.HasPrefix(sum.Violations[0], pkg+" TestOutside: ") {
		t.Fatalf("violations %v", sum.Violations)
	}
	if again, _ := Report(stream(t, res("TestOutside", "pass")), TierUnit); len(again.Violations) != 0 {
		t.Fatal("a unit run reported a violation")
	}
}

func TestReportRefusesGarbage(t *testing.T) {
	if _, err := Report(strings.NewReader("not json\n"), TierUnit); err == nil {
		t.Fatal("garbage accepted")
	}
}

// REQ-TS-0011, REQ-CT-0002: namespace and guest rows are simulated and carry what they ran on;
// unit rows are not simulated.
func TestResultMarkedSimulatedWithProfile(t *testing.T) {
	s := stream(t,
		out("TestNet", "    n.go:1: NMB-TIER netns test=TestNet kernel=6.18.0\n"), res("TestNet", "pass"),
		out("TestVM", "    g.go:1: NMB-TIER guest test=TestVM profile=debian-amd64 image=ab12 accel=\"KVM\" kernel=6.12.107\n"),
		res("TestVM", "fail"),
		out("TestRadio", "    g.go:1: NMB-TIER guest test=TestRadio profile=debian-amd64 features=hwsim\n"),
		res("TestRadio", "pass"),
		res("TestUnit", "pass"))
	sum, err := Report(s, TierGuest)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Row{
		"TestNet": {Package: pkg, Test: "TestNet", Tier: TierNetns, Result: "pass", Profile: "netns",
			Kernel: "6.18.0", Simulated: true},
		"TestVM": {Package: pkg, Test: "TestVM", Tier: TierGuest, Result: "fail", Profile: "debian-amd64",
			Image: "ab12", Accel: "KVM", Kernel: "6.12.107", Simulated: true},
		"TestRadio": {Package: pkg, Test: "TestRadio", Tier: TierGuest, Result: "pass", Profile: "debian-amd64",
			Feature: "hwsim", Simulated: true},
		"TestUnit": {Package: pkg, Test: "TestUnit", Tier: TierUnit, Result: "pass"},
	}
	if len(sum.Rows) != len(want) {
		t.Fatalf("rows %+v", sum.Rows)
	}
	for _, r := range sum.Rows {
		if r != want[r.Test] {
			t.Errorf("row %+v, want %+v", r, want[r.Test])
		}
	}
}

func TestRanLineParses(t *testing.T) {
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Ran(tb, TierGuest, "openwrt-armv8", "cd34", "TCG (KVM not usable: no /dev/kvm)", "6.12.112")
	})
	row, ok := parseTier(rec.Logs()[0])
	if !ok || row.Accel != "TCG (KVM not usable: no /dev/kvm)" || row.Profile != "openwrt-armv8" {
		t.Fatalf("row %+v from %q", row, rec.Logs())
	}
}

// 5.4.1 (c), 5.7.3: in the namespace run, a test skipped without an NMB-NOT-RUN line (after any
// tier.Need) is a violation, and so is a test whose only tier line is not netns or names another
// test; in every run the silent skip is a not-run row, never dropped. Before the fix the stream
// below gave no violation and no row for TestRanThenSkipped.
func TestReportFailsSilentSkipAndWrongTierLine(t *testing.T) {
	events := []event{
		out("TestRanThenSkipped", "    x.go:3: NMB-TIER netns test=TestRanThenSkipped kernel=6.18.0\n"),
		res("TestRanThenSkipped", "skip"),
		out("TestUnitLine", "    x.go:3: NMB-TIER unit test=TestUnitLine\n"), res("TestUnitLine", "pass"),
		out("TestOtherLine", "    x.go:3: NMB-TIER netns test=TestSomeoneElse kernel=6.18.0\n"),
		res("TestOtherLine", "pass"),
		out("TestGood", "    x.go:3: NMB-TIER netns test=TestGood kernel=6.18.0\n"), res("TestGood", "pass"),
	}
	sum, err := Report(stream(t, events...), TierNetns)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{pkg + " TestOtherLine", pkg + " TestRanThenSkipped", pkg + " TestUnitLine"}
	if len(sum.Violations) != len(want) {
		t.Fatalf("violations %v, want one each for %v", sum.Violations, want)
	}
	for i, w := range want {
		if !strings.HasPrefix(sum.Violations[i], w+": ") {
			t.Errorf("violation %d %q, want %s", i, sum.Violations[i], w)
		}
	}
	unit, _ := Report(stream(t, events[:2]...), TierUnit)
	if len(unit.Violations) != 0 || len(unit.SilentSkips) != 1 || len(unit.Rows) != 1 ||
		unit.Rows[0].Result != "not-run" || unit.Rows[0].Reason != ReasonUnrecorded {
		t.Fatalf("unit run: %+v", unit)
	}
	for _, r := range Reasons() {
		if r == ReasonUnrecorded {
			t.Fatal("the report's own reason can be declared")
		}
	}
}

// 5.7.2: a not-run reason is one of the fixed set. Report flags a line with another reason, and
// NotRun fails the test instead of skipping it.
func TestNotRunReasonFromFixedSet(t *testing.T) {
	s := stream(t,
		out("TestOdd", "    a.go:9: NMB-NOT-RUN tier=guest feature=kvm test=TestOdd reason=felt-like-it detail=\"\"\n"),
		res("TestOdd", "skip"))
	if sum, _ := Report(s, TierUnit); len(sum.Violations) != 1 {
		t.Fatalf("violations %v", sum.Violations)
	}
	for _, c := range []struct {
		tier   string
		reason Reason
	}{{TierGuest, "felt-like-it"}, {"cloud", ReasonLockHeld}} {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { NotRun(tb, c.tier, "kvm", c.reason, "") })
		if !rec.WasFatal() || rec.Skipped() {
			t.Errorf("NotRun(%s, %s): fatal %v, skipped %v", c.tier, c.reason, rec.WasFatal(), rec.Skipped())
		}
	}
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { NotRun(tb, TierGuest, "kvm", ReasonKVMNotUsable, "TCG only") })
	if !rec.Skipped() || rec.Failed() {
		t.Fatal("a known reason did not skip")
	}
}

// A harness test is skipped in the gate's own runs and runs only when the harness script names
// its tier; Require gives the script's value and fails without a harness run, a value or a
// harness variable name.
func TestHarnessTier(t *testing.T) {
	t.Setenv(EnvTiers, "unit")
	if _, skipped, failed := runNeed(t, Harness); !skipped || failed {
		t.Fatalf("harness test in a unit run: skipped %v failed %v", skipped, failed)
	}
	t.Setenv("NMB_TIER_TEST_VALUE", "eth9")
	require := func(name string) (string, bool) {
		var v string
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { v = Require(tb, name) })
		return v, rec.Failed()
	}
	if _, failed := require("NMB_TIER_TEST_VALUE"); !failed {
		t.Error("Require outside a harness run did not fail")
	}
	t.Setenv(EnvTiers, "harness")
	if logs, skipped, failed := runNeed(t, Harness); skipped || failed || len(logs) != 1 || !strings.HasPrefix(logs[0], "NMB-TIER harness ") {
		t.Fatalf("harness test in a harness run: skipped %v failed %v logs %v", skipped, failed, logs)
	}
	if v, failed := require("NMB_TIER_TEST_VALUE"); failed || v != "eth9" {
		t.Errorf("Require = %q failed %v, want eth9", v, failed)
	}
	for _, name := range []string{"NMB_TIER_TEST_UNSET", "HOME", EnvTiers} {
		if _, failed := require(name); !failed {
			t.Errorf("Require(%s) did not fail", name)
		}
	}
}
