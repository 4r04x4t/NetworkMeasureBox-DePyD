// Package tier lets a test declare where it must run and reports every test that did not run,
// with its reason, instead of letting it pass silently (brief F-06 5.7). The gate sets the
// tiers of a run in NMB_TESTBED_TIERS; tools/testbed-report turns the lines this package prints
// into testbed.tsv (Report).
package tier

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// Variables the gate and P-02's box runner set (5.7.2, 5.4.7).
const (
	EnvTiers = "NMB_TESTBED_TIERS"
	EnvOnBox = "NMB_TESTBED_ON_BOX"
)

// Line markers read by Report.
const (
	MarkNotRun = "NMB-NOT-RUN"
	MarkTier   = "NMB-TIER"
)

// The tiers.
const (
	TierUnit  = "unit"
	TierNetns = "netns"
	TierGuest = "guest"
	// TierHarness is a root harness script's run (tools/*-harness.sh): the test runs under a
	// unit's own sandbox, in namespaces the script made, and reads the script's values with Require.
	TierHarness = "harness"
)

// Req is one declaration: a tier ("tier:<name>[:<profile>]") or a feature ("feature:<name>").
type Req string

// Netns declares the namespace tier (run N).
const Netns Req = "tier:" + TierNetns

// Unit declares the unit tier explicitly (the default).
const Unit Req = "tier:" + TierUnit

// Harness declares the harness tier: only a harness script's run (NMB_TESTBED_TIERS=harness).
const Harness Req = "tier:" + TierHarness

// Guest declares the guest tier on one profile.
func Guest(profile string) Req { return Req("tier:" + TierGuest + ":" + profile) }

// Feature declares a feature the test needs (5.7.1).
func Feature(name string) Req { return Req("feature:" + name) }

// Features lists the known features.
func Features() []string {
	return []string{"hwsim", "kvm", "kernel-ppp", "procd", "systemd", "landlock", "users", "box"}
}

// profilePattern is the form of a guest profile name.
const profilePattern = `^[a-z0-9][a-z0-9.-]{0,63}$`

// decl is a parsed set of declarations.
type decl struct {
	tier     string
	profile  string
	features []string
}

func parse(reqs []Req) (decl, error) {
	d := decl{tier: TierUnit}
	tiers := 0
	for _, r := range reqs {
		kind, rest, _ := strings.Cut(string(r), ":")
		switch kind {
		case "tier":
			tiers++
			if err := d.setTier(rest); err != nil {
				return decl{}, err
			}
		case "feature":
			if !contains(Features(), rest) {
				return decl{}, fmt.Errorf("unknown feature %q (known: %v)", rest, Features())
			}
			d.features = append(d.features, rest)
		default:
			return decl{}, fmt.Errorf("unknown declaration %q", r)
		}
	}
	if tiers > 1 {
		return decl{}, fmt.Errorf("%d tiers declared; a test runs in one", tiers)
	}
	return d, nil
}

func (d *decl) setTier(rest string) error {
	name, profile, hasProfile := strings.Cut(rest, ":")
	switch {
	case name == TierUnit || name == TierNetns || name == TierHarness:
		if hasProfile {
			return fmt.Errorf("tier %s takes no profile", name)
		}
	case name == TierGuest:
		if !regexp.MustCompile(profilePattern).MatchString(profile) {
			return fmt.Errorf("guest profile %q is not of the form %s", profile, profilePattern)
		}
		d.profile = profile
	default:
		return fmt.Errorf("unknown tier %q", name)
	}
	d.tier = name
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// allTiers lists the known tiers.
func allTiers() []string { return []string{TierUnit, TierNetns, TierGuest, TierHarness} }

// Require returns the value a harness script set in the variable name (NMB_*) for a test that
// declared tier.Harness. Outside a harness run, with a name outside NMB_, or with the variable
// unset or empty, the test fails: a harness test never runs on a default.
func Require(t testing.TB, name string) string {
	t.Helper()
	tv, tset := os.LookupEnv(EnvTiers)
	tiers, err := runTiers(tv, tset)
	if err != nil || !contains(tiers, TierHarness) {
		t.Fatalf("tier.Require(%s): not a harness run (%s=%q)", name, EnvTiers, tv)
		return ""
	}
	if !strings.HasPrefix(name, "NMB_") || strings.HasPrefix(name, "NMB_TESTBED_") {
		t.Fatalf("tier.Require: %q is not a harness variable (NMB_*, not NMB_TESTBED_*)", name)
		return ""
	}
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("tier.Require: the harness run did not set %s", name)
	}
	return v
}

// runTiers reads the tiers of this run: unset means unit only; a set value must be a
// comma-separated list of known tiers, else it is an error (never replaced by a default).
func runTiers(value string, set bool) ([]string, error) {
	if !set {
		return []string{TierUnit}, nil
	}
	var out []string
	for _, p := range strings.Split(value, ",") {
		if !contains(allTiers(), p) {
			return nil, fmt.Errorf("%s=%q: %q is not a tier", EnvTiers, value, p)
		}
		out = append(out, p)
	}
	return out, nil
}

// onBox reads the box-mode flag: unset or "1"; anything else is an error.
func onBox(value string, set bool) (bool, error) {
	if !set {
		return false, nil
	}
	if value != "1" {
		return false, fmt.Errorf("%s=%q: only 1 or unset", EnvOnBox, value)
	}
	return true, nil
}

// Need declares where the test runs. Outside that tier, or in box mode for a test without the
// box feature, the test is skipped with one NMB-NOT-RUN line. When the test runs, an NMB-TIER line
// says so. A bad declaration or a bad tier variable fails the test.
func Need(t testing.TB, reqs ...Req) {
	t.Helper()
	d, err := parse(reqs)
	if err != nil {
		t.Fatalf("tier.Need: %v", err)
		return
	}
	tv, tset := os.LookupEnv(EnvTiers)
	tiers, err := runTiers(tv, tset)
	if err != nil {
		t.Fatalf("tier.Need: %v", err)
		return
	}
	bv, bset := os.LookupEnv(EnvOnBox)
	box, err := onBox(bv, bset)
	if err != nil {
		t.Fatalf("tier.Need: %v", err)
		return
	}
	if !contains(tiers, d.tier) {
		skip(t, d, ReasonTierNotInRun, "this run: "+strings.Join(tiers, ","))
		return
	}
	if box && !contains(d.features, "box") {
		skip(t, d, ReasonBoxScope, "")
		return
	}
	t.Logf("%s %s test=%s%s", MarkTier, d.tier, t.Name(), d.facts())
}

// facts are the extra fields of an NMB-TIER line: the profile, the features and, for the
// namespace tier, the kernel release the namespaces belong to.
func (d decl) facts() string {
	var b strings.Builder
	if d.profile != "" {
		fmt.Fprintf(&b, " profile=%s", d.profile)
	}
	if len(d.features) > 0 {
		fmt.Fprintf(&b, " features=%s", strings.Join(d.features, ","))
	}
	if d.tier == TierNetns {
		fmt.Fprintf(&b, " kernel=%s", kernelRelease())
	}
	return b.String()
}

// kernelRelease is uname's release, or "unknown".
func kernelRelease() string {
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return "unknown"
	}
	var b strings.Builder
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		b.WriteByte(byte(c)) // #nosec G115 -- uname's release is ASCII; the byte keeps it as it is
	}
	return strings.ReplaceAll(b.String(), " ", "_")
}

// Ran records what a running test ran on, for the guest runner: profile, image SHA-256, the
// accelerator (KVM or TCG with its reason) and the guest's kernel release (REQ-CT-0002).
func Ran(t testing.TB, tierName, profile, image, accel, kernel string) {
	t.Helper()
	t.Logf("%s %s test=%s profile=%s image=%s accel=%q kernel=%s", MarkTier, tierName, t.Name(),
		profile, image, accel, kernel)
}

// NotRun ends a running test as not run, for a reason found after Need (a lock held, KVM not
// usable, a module not loaded). tier and feature say what could not be provided. A reason outside
// the fixed set of Reasons() or an unknown tier fails the test instead (5.7.2).
func NotRun(t testing.TB, tierName, feature string, r Reason, detail string) {
	t.Helper()
	if !knownReason(r) {
		t.Fatalf("tier.NotRun: reason %q is not in the fixed set %v", r, Reasons())
		return
	}
	if !contains(allTiers(), tierName) {
		t.Fatalf("tier.NotRun: %q is not a tier", tierName)
		return
	}
	skip(t, decl{tier: tierName, features: []string{feature}}, r, detail)
}

func skip(t testing.TB, d decl, r Reason, detail string) {
	t.Helper()
	feature := "-"
	if len(d.features) > 0 && d.features[0] != "" {
		feature = strings.Join(d.features, ",")
	}
	t.Skipf("%s tier=%s feature=%s test=%s reason=%s detail=%q", MarkNotRun, d.tier, feature, t.Name(), r, detail)
}
