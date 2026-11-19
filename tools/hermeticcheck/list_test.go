package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListTierNetnsAndGuest(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := run([]string{"-module", "nmb", "-list-tier", "netns", testMod}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d %s", rc, errb.String())
	}
	want := "nmb/internal/sample/netnspkg\t^(TestArgCalledLiteral|TestArgFnNotLiteral|TestArgHostCall|TestArgNoUnprivICMPCount|TestArgNotT|TestArgRoleBodyCall|TestArgRoleBodyNotLiteral|TestArgRoleCount|TestArgRoleNameNotLiteral|TestArgUsersCount|TestArgUsersNotLiteral|TestBad|TestGood|TestGoodOptions|TestNeedArgumentOnHost)$\n" +
		"nmb/platform/linux/addr\t^(TestAddrAdd)$\n" +
		"nmb/platform/linux/link\t^(TestLinkSet)$\n" + "nmb/platform/linux/route\t^(TestRouteAdd)$\n" +
		"nmb/platform/linux/rtnl\t^(TestLinkAdd)$\n"
	if out.String() != want {
		t.Fatalf("netns list %q", out.String())
	}
	out.Reset()
	run([]string{"-module", "nmb", "-list-tier", "guest", testMod}, &out, &errb)
	if out.String() != "nmb/internal/sample/guestpkg\t^(TestBootSample)$\n" {
		t.Fatalf("guest list %q", out.String())
	}
	if rc := run([]string{"-module", "nmb", "-list-tier", "cloud", testMod}, &out, &errb); rc != 2 {
		t.Fatalf("an unknown tier: rc %d", rc)
	}
}

// Every allowed place names its rules and a reason; F-06's own places are on it; a bad entry is
// refused.
func TestAllowedPlacesListed(t *testing.T) {
	if err := validatePlaces(Allowed()); err != nil {
		t.Fatal(err)
	}
	need := map[string]bool{"tools/clockjump": false, "tools/guestrun": false, "internal/testbed/tier": false,
		"internal/testbed/guest": false, "internal/testbed/netns": false, "tools/hermeticcheck": false}
	for _, p := range Allowed() {
		if _, ok := need[p.Dir]; ok {
			need[p.Dir] = true
		}
	}
	for d, ok := range need {
		if !ok {
			t.Errorf("%s is not on the list", d)
		}
	}
	for _, bad := range []Place{{Dir: "x", Kind: KindBoth}, {Dir: "x", Kind: KindBoth, Reason: "r", Rules: []string{"everything"}},
		{Dir: "x", Kind: "all", Reason: "r"}} {
		if validatePlaces([]Place{bad}) == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	var out, errb bytes.Buffer
	if rc := run([]string{"-allowed"}, &out, &errb); rc != 0 || strings.Count(out.String(), "\n") != len(Allowed())+len(AllowedNames())+len(AllowedFiles()) {
		t.Fatalf("-allowed: rc %d, %d lines", rc, strings.Count(out.String(), "\n"))
	}
	if err := validateNames(AllowedNames()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []NamePlace{{Dir: "x", Kind: KindBoth, Rule: RuleRealClock, Reason: "r"},
		{Dir: "x", Kind: KindBoth, Rule: RuleRealClock, Names: []string{"ClockGettime"}, Reason: "r"},
		{Dir: "x", Kind: KindBoth, Rule: "everything", Names: []string{"a.B"}, Reason: "r"}} {
		if validateNames([]NamePlace{bad}) == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := run([]string{"-module", "nmb", testMod}, &out, &errb); rc != 1 {
		t.Fatalf("findings: rc %d", rc)
	}
	if rc := run([]string{"-module", "nmb", "testdata/mod/internal/sample/other/none"}, &out, &errb); rc != 2 {
		t.Fatalf("a missing folder: rc %d", rc)
	}
	if rc := run([]string{"a", "b"}, &out, &errb); rc != 2 {
		t.Fatalf("two folders: rc %d", rc)
	}
	clean := t.TempDir()
	if err := os.WriteFile(filepath.Join(clean, "ok.go"), []byte("package ok\n\nfunc F() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if rc := run([]string{"-module", "nmb", clean}, &out, &errb); rc != 0 || !strings.Contains(out.String(), "no findings") {
		t.Fatalf("a clean module: rc %d %q", rc, out.String())
	}
}
