package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

const testMod = "testdata/mod"

func findings(t *testing.T) []Finding {
	t.Helper()
	m, err := load(testMod, "nmb")
	if err != nil {
		t.Fatal(err)
	}
	return check(m)
}

// wants reads the "// want:rule,rule" comments of the test data: file:line:rule for each.
func wants(t *testing.T) []string {
	t.Helper()
	td := os.DirFS(testMod)
	var out []string
	err := fs.WalkDir(td, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := fs.ReadFile(td, p)
		out = append(out, wantsOf(p, data)...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func wantsOf(name string, data []byte) []string {
	var out []string
	re := regexp.MustCompile(`// want:([a-z,]+)`)
	for n, line := range strings.Split(string(data), "\n") {
		m := re.FindStringSubmatch(line)
		for _, r := range strings.Split(group1(m), ",") {
			if r != "" {
				out = append(out, fmt.Sprintf("%s:%d:%s", name, n+1, r))
			}
		}
	}
	return out
}

func group1(m []string) string {
	if m == nil {
		return ""
	}
	return m[1]
}

// Every rule has a positive and a negative case in the test data (each file kind): the findings
// are exactly the lines marked "want", no more and no fewer.
func TestFindingsMatchWantComments(t *testing.T) {
	var got []string
	for _, f := range findings(t) {
		got = append(got, fmt.Sprintf("%s:%d:%s", f.File, f.Line, f.Rule))
	}
	sort.Strings(got)
	want := wants(t)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings differ from the want comments\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// has reports whether a finding of rule is in file at a line whose text contains marker.
func has(t *testing.T, file, rule, marker string) bool {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(testMod), file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for _, f := range findings(t) {
		if f.File == file && f.Rule == rule && f.Line <= len(lines) && strings.Contains(lines[f.Line-1], marker) {
			return true
		}
	}
	return false
}

const (
	prodFile  = "internal/sample/prod/prod.go"
	testsFile = "internal/sample/tests/x_test.go"
)

func TestFlagsTimeNow(t *testing.T) {
	if !has(t, prodFile, RuleRealClock, "time.Now()") {
		t.Fatal("time.Now in product code not flagged")
	}
}

func TestFlagsTimeNowInTest(t *testing.T) {
	if !has(t, testsFile, RuleRealClock, "time.Now()") || !has(t, testsFile, RuleRealClock, "time.Since") {
		t.Fatal("real-clock calls in a test file not flagged")
	}
	if has(t, testsFile, RuleRealClock, "time.Duration(5)") {
		t.Fatal("a Duration constant flagged")
	}
}

func TestFlagsAfterFuncTickerUntil(t *testing.T) {
	for _, s := range []string{"time.AfterFunc", "time.NewTicker", "time.Until"} {
		if !has(t, prodFile, RuleRealClock, s) {
			t.Errorf("%s not flagged", s)
		}
	}
}

func TestFlagsContextWithTimeout(t *testing.T) {
	if !has(t, prodFile, RuleRealClock, "context.WithTimeout") || !has(t, testsFile, RuleRealClock, "context.WithDeadline") {
		t.Fatal("context deadlines on the real clock not flagged")
	}
}

func TestFlagsExecCommand(t *testing.T) {
	if !has(t, prodFile, RuleExec, `"os/exec"`) {
		t.Fatal("os/exec in product code not flagged")
	}
}

func TestFlagsExecInTest(t *testing.T) {
	if !has(t, testsFile, RuleExec, `"os/exec"`) {
		t.Fatal("os/exec in a test file not flagged")
	}
}

// 5.8: absolute paths under every machine folder of the rule, one test-data line each.
func TestFlagsProcPathInTest(t *testing.T) {
	for _, p := range absPrefixes() {
		found := false
		for _, f := range findings(t) {
			if f.File == testsFile && f.Rule == RuleAbsPath && strings.Contains(f.Msg, `"`+p) {
				found = true
			}
		}
		if !found {
			t.Errorf("no test-data path under %s flagged", p)
		}
	}
	if len(absPrefixes()) != 7 {
		t.Errorf("the rule names %v; 5.8 names /proc, /sys, /run, /etc, /var, /dev and /tmp", absPrefixes())
	}
	for _, ok := range []string{"/dev/null", "/procfs", "/system", "relative/proc"} {
		if has(t, testsFile, RuleAbsPath, ok) {
			t.Errorf("%s flagged", ok)
		}
	}
	if has(t, prodFile, RuleAbsPath, "/proc/net/dev") {
		t.Fatal("the test-file rule was applied to product code")
	}
}

// REQ-CL-0234 (no internet): an address that is not loopback or reserved, all interfaces, and
// the documentation domains example.com/.net/.org, which IANA serves, are refused as targets.
func TestFlagsDialNonLoopback(t *testing.T) {
	for _, s := range []string{"10.1.2.3:80", "www.example.org", `":80"`} {
		if !has(t, testsFile, RuleDial, s) {
			t.Errorf("dial %s not flagged", s)
		}
	}
}

func TestAllowsReservedDial(t *testing.T) {
	for _, s := range []string{"203.0.113.5:80", "127.0.0.1:0", "box.example.invalid", "isp.example.test:8080",
		`LookupHost("box.test")`, `h.Get("Content-Type")`} {
		if has(t, testsFile, RuleDial, s) {
			t.Errorf("dial %s flagged", s)
		}
	}
}

// REQ-CL-0234, REQ-CL-0230 (round 2 finding): http.DefaultClient.Get, NewRequest with Do, and
// name lookups through net and a Resolver are network calls like net.Dial. Before the fix the
// test data below gave no finding.
func TestFlagsClientAndLookupCalls(t *testing.T) {
	for _, s := range []string{"api.ipify.org", "ipinfo.io/json", `LookupHost("www.google.com")`, `"dns.google"`} {
		if !has(t, testsFile, RuleDial, s) {
			t.Errorf("%s not flagged", s)
		}
	}
}

// 5.8: literal host names not from reserved are refused: in a URL and in host:port any name
// that can resolve publicly, as a bare word a name below a common public top-level name that is
// not a documentation name. Dotted identifiers and module paths are not host names.
func TestFlagsHostNameLiterals(t *testing.T) {
	for _, s := range []string{"speedtest.net", "smtp.gmail.com:587", "mail.example.com:587", "stream.example.com",
		"api.ipify.org", "www.google.com", "www.example.org"} {
		if !has(t, testsFile, RuleLiteral, s) {
			t.Errorf("%s not flagged", s)
		}
	}
	for _, s := range []string{"isp.example.com and box.example.org", "python.db.live", "[2001:db8::1]",
		"isp.example.test:8080", "box.example.invalid"} {
		if has(t, testsFile, RuleLiteral, s) {
			t.Errorf("%s flagged", s)
		}
	}
	if got := hostTokens("a.com b.com, c.net; x.io:443 http://u:p!@d.org:1/ ok.test"); strings.Join(got, " ") != "d.org a.com b.com c.net x.io" {
		t.Errorf("hostTokens: %q", got)
	}
}

// A dot import hides the package of a name (". \"time\"" and then Now()), so it is refused.
func TestFlagsDotImport(t *testing.T) {
	if !has(t, "internal/sample/tests/dot_test.go", RuleDotImport, `. "time"`) {
		t.Fatal("a dot import not flagged")
	}
}

func TestFlagsGetenv(t *testing.T) {
	if !has(t, prodFile, RuleGetenv, "os.Getenv") {
		t.Fatal("os.Getenv in product code not flagged")
	}
}

func TestFlagsGetenvInTest(t *testing.T) {
	for _, s := range []string{"os.Getenv", "os.Environ", "os.ExpandEnv", "syscall.Environ"} {
		if !has(t, testsFile, RuleGetenv, s) {
			t.Errorf("%s not flagged", s)
		}
	}
	if has(t, testsFile, RuleGetenv, "t.Setenv") || has(t, testsFile, RuleGetenv, "os.Expand(") {
		t.Fatal("t.Setenv or the pure os.Expand flagged")
	}
}

func TestFlagsBareSkip(t *testing.T) {
	if !has(t, testsFile, RuleBareSkip, "no reason") || has(t, testsFile, RuleBareSkip, "after Need") {
		t.Fatal("bare skip rule wrong")
	}
	if !has(t, testsFile, RuleBareSkip, "skip := t.Skip") {
		t.Fatal("a skip through a function value not flagged")
	}
}

// Decision Q6: an N-01 backend may not import the test bed (nor any product package).
func TestFlagsTestbedImportInProduct(t *testing.T) {
	if !has(t, "platform/linux/rtnl/rtnl.go", RuleTestbedImport, "testbed/nl") || !has(t, prodFile, RuleTestbedImport, "testbed/reserved") {
		t.Fatal("a product import of the test bed not flagged")
	}
}

func TestFlagsMissingTestMain(t *testing.T) {
	if !has(t, "internal/sample/nomain/y_test.go", RuleTestMain, "package nomain") {
		t.Fatal("a test package without host.Main not flagged")
	}
}

func TestFlagsNetnsStatementOutsideBed(t *testing.T) {
	f := "internal/sample/netnspkg/z_test.go"
	if !has(t, f, RuleNetnsShape, "TestBad") || has(t, f, RuleNetnsShape, "TestGood") {
		t.Fatal("netns shape rule wrong")
	}
}

func TestFlagsNetnsPackageTestMainExtra(t *testing.T) {
	if !has(t, "internal/sample/netnspkg/z_test.go", RuleNetnsMain, "TestMain") {
		t.Fatal("TestMain with an extra statement in a netns package not flagged")
	}
}

func TestAllowsNetnsPackageTestMainHostMain(t *testing.T) {
	netnsMains := map[string]bool{"internal/sample/netnspkg/z_test.go": true, "platform/linux/rtnl/rtnl_test.go": true,
		"platform/linux/addr/addr_test.go": true, "platform/linux/route/route_test.go": true}
	for _, f := range findings(t) {
		if f.Rule == RuleNetnsMain && !netnsMains[f.File] {
			t.Fatalf("flagged %+v", f)
		}
		if strings.HasPrefix(f.File, "platform/linux/link/") || strings.HasPrefix(f.File, "platform/linux/unitonly/") {
			t.Fatalf("flagged %+v", f)
		}
	}
	if has(t, "internal/sample/guestpkg/g_test.go", RuleTestMain, "TestMain") {
		t.Fatal("a TestMain of host.Main(m) flagged")
	}
}

func TestFlagsManualSourceInProduct(t *testing.T) {
	if !has(t, prodFile, RuleManualSource, "NewManualSource") {
		t.Fatal("clock.NewManualSource in product code not flagged")
	}
	if len(relaxedFor("internal/testbed/clock", false)) == 0 || !contains(relaxedFor("internal/testbed/clock", false), RuleManualSource) {
		t.Fatal("the test bed may not use the manual source")
	}
	if !contains(relaxedFor("internal/clock", true), RuleManualSource) || contains(relaxedFor("internal/clock", false), RuleManualSource) {
		t.Fatal("C-05's scope: its tests only")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The test bed's own tests have no blanket exemption.
func TestTestbedTestsCheckedLikeOthers(t *testing.T) {
	if !has(t, "internal/testbed/fakes/dns/dns_test.go", RuleRealClock, "time.Now") {
		t.Fatal("time.Now in a test of internal/testbed/fakes/dns not flagged")
	}
	if has(t, "internal/testbed/clock/clock_test.go", RuleRealClock, "time.Now") ||
		!has(t, "internal/testbed/clock/clock_test.go", RuleAbsPath, "/proc/uptime") {
		t.Fatal("the clock tests' entry relaxes more or less than the real clock")
	}
}

func TestFlagsInitCallsNetwork(t *testing.T) {
	if !has(t, prodFile, RuleInit, "net.Interfaces") {
		t.Fatal("network call reached from package initialisation not flagged")
	}
}

func TestFlagsVarInitCallsExec(t *testing.T) {
	if !has(t, prodFile, RuleInit, `exec.Command("ip") // want:init`) || !has(t, prodFile, RuleInit, "os.Getpid") {
		t.Fatal("variable initialisers with process calls not flagged")
	}
}

func TestFlagsInitThroughSamePackageCall(t *testing.T) {
	if !has(t, prodFile, RuleInit, "net.Interfaces") || !has(t, prodFile, RuleInit, "go helper()") {
		t.Fatal("calls through same-package functions or a goroutine not flagged")
	}
}

func TestFlagsInitCallsUnmarkedModuleFunc(t *testing.T) {
	if !has(t, prodFile, RuleInit, "other.Unmarked") || !has(t, "internal/sample/other/other.go", RuleInit, "os.Hostname") {
		t.Fatal("unmarked module function or a marked one doing I/O not flagged")
	}
	if has(t, prodFile, RuleInit, "other.Marked()") {
		t.Fatal("a marked, clean module function flagged")
	}
}

// 5.8, 5.4.1 (e) (round 2 finding): package initialisation reaches I/O through a function value
// in a variable, a closure that sync.OnceValue or slices.SortFunc runs, a named function passed
// as a value, a generic function and a method value. Before the fix none of these was flagged.
func TestFlagsInitThroughFunctionValues(t *testing.T) {
	for _, s := range []string{"var readFile = os.ReadFile", "var dial = net.Dial", "h, _ := os.Hostname() // want:init\n\treturn h\n})",
		"os.Getwd", "os.Remove", "net.Interfaces() // want:init\n\treturn zero"} {
		marker, _, _ := strings.Cut(s, "\n")
		if !has(t, prodFile, RuleInit, marker) {
			t.Errorf("%s not flagged", marker)
		}
	}
	data, err := os.ReadFile(filepath.Join(testMod, prodFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for _, f := range findings(t) {
		if f.File == prodFile && f.Rule == RuleInit && strings.Contains(lines[f.Line-1], "time.Duration{") {
			t.Error("time constants in a variable initialiser flagged")
		}
	}
	hostnames := 0
	for _, f := range findings(t) {
		if f.File == prodFile && f.Rule == RuleInit && strings.Contains(lines[f.Line-1], "os.Hostname") {
			hostnames++
		}
	}
	if hostnames != 2 {
		t.Errorf("os.Hostname flagged %d times; want the closure and the method value", hostnames)
	}
}

func TestAllowsInitRegexpAndEmbed(t *testing.T) {
	for _, s := range []string{"regexp.MustCompile", "embed.FS", "reserved.Host", "time.UTC", "fmt.Sprintf"} {
		if has(t, prodFile, RuleInit, s) {
			t.Errorf("%s flagged", s)
		}
	}
	if !has(t, prodFile, RuleInit, "time.Local") || !has(t, prodFile, RuleInit, "fmt.Println") {
		t.Fatal("time.Date without UTC or fmt.Println in init not flagged")
	}
}

func TestFlagsLiterals(t *testing.T) {
	if !has(t, testsFile, RuleLiteral, "06:16:3e") || !has(t, testsFile, RuleLiteral, "fd12:3456::1") || !has(t, testsFile, RuleLiteral, "10.1.2.3") {
		t.Fatal("non-reserved literals not flagged")
	}
	for _, s := range []string{"02:00:00:01:02:03", "192.0.2.10", "6.12.107"} {
		if has(t, testsFile, RuleLiteral, s) {
			t.Errorf("%s flagged", s)
		}
	}
}

func TestListTierNetnsAndGuest(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := run([]string{"-module", "nmb", "-list-tier", "netns", testMod}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d %s", rc, errb.String())
	}
	want := "nmb/internal/sample/netnspkg\t^(TestBad|TestGood)$\n" + "nmb/platform/linux/addr\t^(TestAddrAdd)$\n" +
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
	if rc := run([]string{"-allowed"}, &out, &errb); rc != 0 || strings.Count(out.String(), "\n") != len(Allowed()) {
		t.Fatalf("-allowed: rc %d, %d lines", rc, strings.Count(out.String(), "\n"))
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
