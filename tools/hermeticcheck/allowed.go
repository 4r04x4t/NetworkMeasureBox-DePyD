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
	return slices.Concat(basePlaces(), literalPlacesA(), literalPlacesB())
}

// basePlaces are the places of F-06 and the packages after it.
func basePlaces() []Place {
	return []Place{
		{"internal/testbed/clock", KindProduct, []string{RuleRealClock}, "BlockUntilWaiters waits in real time, bounded by its limit (5.1.2)"},
		{"internal/testbed/tier", KindProduct, []string{RuleRealClock, RuleGetenv}, "RealDeadline fails a hung test; reading NMB_TESTBED_TIERS and NMB_TESTBED_ON_BOX is its job (5.7.2)"},
		{"internal/testbed/host", KindProduct, []string{RuleExec, RuleGetenv}, "Main, Guard and ReExec set and check HOME, TMPDIR, GOTMPDIR, XDG_* and the role variable, and re-execute the test binary only (5.2.2, 5.2.6)"},
		{"internal/testbed/netns", KindProduct, []string{RuleExec, RuleGetenv}, "making and checking the bed: re-exec of the test binary, newuidmap/newgidmap by absolute path, programs that are not ours by absolute path in a node (Node.Exec, 5.4.2), its marker, NMB_TESTBED_ALLOW_MODULE_LOAD, NMB_TESTBED_ON_BOX (no module loading in box mode) and NMB_TESTBED_ARM_PROBES (run N-arm) (5.4.1, 5.4.4, 5.4.7; part F-06b)"},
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
		{"internal/speed/ookla", KindProduct, []string{RuleExec}, "M-10: one-shot run of the pinned, hash-checked Ookla program (brief M-10 B-01 until F-04d's runner takes HOME/XDG/TMPDIR)"},
		{"internal/ooni", KindTest, []string{RuleLiteral, RuleAbsPath}, "M-13: the target URL vectors name loopback, private, link-local, shared, reserved, multicast, numeric-host and local names as data of what ValidTarget refuses (Python's validate_target_url made stricter); the reports folder test plants a link to /etc/passwd that must not be followed; nothing is dialled or opened outside t.TempDir"},
		{"internal/oonisvc", KindTest, []string{RuleLiteral}, "M-13: the run request vectors name the documentation host and a loopback address as data of what the service takes and refuses; nothing is dialled"},
		{"internal/web/api/ooniweb", KindTest, []string{RuleLiteral}, "M-13: the run route's vectors name the documentation host and a private address as data of what the area refuses; nothing is dialled"},
		{"internal/oonisvc", KindProduct, []string{RuleExec}, "M-13: nmb-ooni.service starts OONI's pinned miniooni through the open file it hashed (/proc/self/fd/N), checked arguments as a list, no shell, a fixed environment, its own process group, bounded to 2 h"},
		{"cmd/nmb-update-apply", KindProduct, []string{RuleExec, RuleRealClock}, "P-02's root helper: runs systemctl and the new and installed nmbd --version/--status by absolute path, no shell, empty environment, each bounded by a real-time timeout"},
		{"internal/remote", KindProduct, []string{RuleExec, RuleRealClock}, "P-16's root helper: runs systemctl and the base's remote shell server (-t, -T) by absolute path, no shell, empty environment, each bounded by a timeout"},
		{"cmd/nmb-remote-apply", KindProduct, []string{RuleRealClock}, "P-16's root helper: the confirm window is wall time (it survives a reboot)"},
		{"internal/obs/svclog", KindProduct, []string{RuleGetenv}, "C-03c: a service's log reads $JOURNAL_STREAM to know its stream is the journal (F-04c 3.5.1)"},
		{"internal/proxy", KindProduct, []string{RuleRealClock}, "N-11p: nmb-proxy's socket deadlines, head and idle timeouts are real time (ServeSystem gives time.Now and time.After to the Server)"},
		{"cmd/nmb-proxy", KindProduct, []string{RuleRealClock}, "N-11p: the status command's socket deadline"},
		{"internal/proxy", KindTest, []string{RuleLiteral, RuleRealClock}, "N-11p's target policy vectors name the private and reserved ranges it refuses (as data; nothing is dialled but the loopback echo of the test)"},
		{"cmd/nmb-iperf3", KindProduct, []string{RuleRealClock}, "G3c: the status and on/off commands' socket deadline"},
		{"cmd/nmb-capture", KindProduct, []string{RuleRealClock}, "G7b: the capture's limit of seconds and the pcap's time stamps are wall time"},
		{"internal/capture", KindTest, []string{RuleLiteral, RuleRealClock, RuleAbsPath}, "G7b: the filter vectors name a link-local address with a zone as data; the netns test captures real packets for two real seconds; TestHarnessUnit (tier.Harness, tools/unit-harness.sh) reads its own /proc/self/status for its capabilities"},
		{"internal/iperfsrv/...", KindTest, []string{RuleLiteral, RuleRealClock, RuleExec, RuleBareSkip}, "G3c: the server is driven by real clients over loopback in real time (the box's own iPerf3 client, and upstream iperf3 run by absolute path when installed, as internal/speed/iperf3's interop tests); the peer policy's vectors name private, link-local, mapped, shared and public addresses as data, nothing is dialled but loopback; TestStreamsMissing skips under -short (it waits for the real 10 s stream bound)"},
		{"internal/trace", KindTest, []string{RuleLiteral}, "G3a's hop classification and resolver vectors name private, shared (RFC 6598), link-local, mapped, multicast and public addresses as data of the classes under test; nothing is dialled but loopback and one documentation address"},
		{"internal/update", KindTest, []string{RuleLiteral}, "the release host rule's tests name the two allowed hosts (owner decision D2) as data; nothing is fetched or dialled"},
		{"tools/depcheck", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"tools/depcheck", KindTest, []string{RuleLiteral}, "its table tests carry the project addresses of real dependencies (go.dev, git-scm.com) as data of the DEPENDENCIES.md rows they parse; nothing is fetched or dialled"},
		{"tools/privscan", KindBoth, append(f00Rules(), RuleLiteral, RuleBareSkip), "F-00's tool, written before the test bed and checked by F-00's own gate; the privacy scanner's tests need addresses and MACs that are not reserved, and skip the history case without git"},
		{"tools/cleancode", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"tools/gosecvet", KindBoth, f00Rules(), "F-00's tool, written before the test bed and checked by F-00's own gate"},
		{"internal/testbed/netns", KindTest, []string{RuleAbsPath}, "the isolation tests must read /proc/self/ns/*, /proc/<pid>/ns/*, /proc/self/uid_map, /proc/net/route, /proc/net/ipv6_route and /sys/class/net of the bed and its parent; the Users, time-namespace and ICMP tests read /proc/self/status, /proc/uptime and /proc/sys/net/ipv4/ping_group_range; the process tests read /proc/<pid>/stat and /proc/<pid>/cmdline of the bed's own PID namespace and run /bin/sh and /bin/sleep through Node.Exec (docs/DEPENDENCIES.md)"},
		{"internal/testbed/clock", KindTest, []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Since"}, "TestNoRealSleep proves that 100 virtual hours take under 1 s of real time: one real reading before and after; no other real-clock call"},
		{"internal/testbed/tier", KindTest, []string{RuleRealClock + ":time.Sleep"}, "TestRealDeadlineFailsHungTest needs a test that really hangs, bounded by the 200 ms deadline under test; no other real-clock call"},
		{"internal/testbed/guest", KindTest, []string{RuleAbsPath}, "TestBoot* check that QEMU's /proc/<pid>/fd holds the lock file (5.6.1)"},
		{"internal/testbed/host", KindTest, []string{RuleGetenv}, "the environment guard's own test must see whether the process still has a variable (TestEnvClearsAndRefusesUnsetReads)"},
		{"cmd/nmbd", KindTest, []string{RuleGetenv}, "F-00's TestHelpChangesNothing (F00-R09) compares the whole environment before and after --help with os.Environ; it checks that nothing changed and depends on no value"},
		{"internal/testbed/reserved", KindTest, []string{RuleLiteral}, "the negative cases of the reserved-value checks are addresses and MACs that are not reserved, by design"},
	}
}

// NamePlace relaxes one rule in one place for the named selectors only ("import/path.Name"),
// where relaxing the whole rule would allow more than the place needs.
type NamePlace struct {
	Dir    string
	Kind   string
	Rule   string
	Names  []string
	Reason string
}

// AllowedNames lists the places that are allowed single names of a rule.
func AllowedNames() []NamePlace {
	return []NamePlace{
		{"internal/testbed/netns", KindBoth, RuleRealClock, []string{unixPath + ".ClockGettime"},
			"the offsets of a new time namespace are the wanted uptime minus the clocks' reading now (newTimeNS, time_namespaces(7)), and the role of TestTimeNamespaceUptime reads CLOCK_MONOTONIC of the time namespace it measures (5.1.4)"},
	}
}

// FilePlace relaxes rules for one file only (repository path), where a package-wide place would
// allow more than the file needs. A rule written "rule:pkg.Name" is relaxed for that one call only.
type FilePlace struct {
	File   string
	Rules  []string
	Reason string
}

// AllowedFiles lists the single files of F-05a's golden harness (tests/golden): it drives the
// Python reference and the golden capture, so these files hold what the rules refuse elsewhere.
// No folder of tests/ is relaxed as a whole. INT-1 adds single files of nmbd's entry point and of
// build tools merged after F-06b, each for the rule or call it needs.
func AllowedFiles() []FilePlace {
	const ref = "it drives the Python reference / the golden capture (F-05a)"
	return append([]FilePlace{
		{"tests/golden/p0_test.go", []string{RuleExec, RuleBareSkip, RuleInit, RuleGetenv + ":os.Getenv", RuleGetenv + ":os.Environ"},
			ref + ": TestP0 re-executes the test binary as the planted gate package with its case folder in the environment; TestP0Helper is that child and skips outside it; init registers the planted group"},
		{"tests/golden/goldenfile/suite.go", []string{RuleGetenv + ":os.Getenv"}, ref + ": the gate names the package under test in NMB_GATE_PACKAGE"},
		{"tests/golden/goldenfile/run.go", []string{RuleInit}, ref + ": the differential run's -nmb.diff.* flags are declared at package level, as the flag package needs"},
		{"tests/golden/goldentool/main.go", []string{RuleGetenv + ":os.Getenv"}, ref + ": NMB_GOLDEN_DIR points the capture tool at a golden folder"},
		{"tests/golden/goldentool/newcase.go", []string{RuleGetenv + ":os.Getenv"}, ref + ": plant-review runs only inside the reference self-test (NMB_PYREF_SELFTEST)"},
		{"tests/golden/goldentool/merge.go", []string{RuleRealClock + ":time.Now"}, ref + ": a capture marks a stale case with the real date it was found"},
		{"tests/golden/exchange_test.go", []string{RuleInit}, ref + ": init registers the planted exchange group"},
		{"tests/golden/selftest/golden_test.go", []string{RuleInit}, ref + ": init registers the self-test's group"},
		{"tests/golden/check_test.go", []string{RuleAbsPath}, ref + ": a patch path the case check must refuse (data, never opened)"},
		{"tests/golden/help_test.go", []string{RuleAbsPath}, ref + ": the Python reference's recorded event paths (data, never opened)"},
		{"tests/golden/limits_test.go", []string{RuleAbsPath}, ref + ": a sink path the case check must refuse (data, never opened)"},
		{"tests/golden/goldenfile/limits_test.go", []string{RuleAbsPath}, ref + ": the path limits' own accepted and refused paths (data, never opened)"},
		{"tests/golden/goldenfile/pair_test.go", []string{RuleAbsPath}, ref + ": a recorded event path of the reference (data, never opened)"},
		{"tests/golden/goldenfile/protocol_test.go", []string{RuleAbsPath}, ref + ": a path the protocol must refuse (data, never opened)"},
		{"cmd/nmbd/main.go", []string{RuleGetenv + ":os.Getenv"}, "main is the composition root: it hands os.Getenv to applyProfile as a function, which its tests replace (INT-1)"},
		{"tools/router/ipktool/usign_interop_test.go", []string{RuleExec, RuleBareSkip, RuleGetenv + ":os.Getenv"},
			"TestUsignInterop runs OpenWrt's real usign under qemu-mips-static when tools/router/build.sh names the rootfs in NMB_ROUTER_ROOTFS, and skips without it (INT-1)"},
		{"tools/router/ipktool/ipktool_test.go", []string{RuleAbsPath}, "paths inside the .ipk under test (/etc/init.d/nmbd): data of the package, never opened (INT-1)"},
		{"internal/speed/iperf3/window_netns_test.go", []string{RuleAbsPath, RuleGetenv + ":os.Getenv"},
			"FIX-rcvbuf's TestWindowAtLongRTT sets and reads /proc/sys/net/ipv4/tcp_rmem inside the netns bed's own network namespace (never the PC's; the autotuning ceiling under test has no fake), and NMB_IPERF3_WINDOW_MATRIX only adds the slow cases of the full matrix"},
		{"tools/router/ipktool/files_test.go", []string{RuleAbsPath}, "the sysupgrade keep.d entry /etc/nmb/ is the file's expected text, never opened (INT-1)"},
		{"tools/openercheck/bypass_test.go", []string{RuleAbsPath}, "the planted embedded file names /etc/nmb/nmb.conf as text the checker must find, never opened (INT-1)"},
		{"tools/openercheck/main_test.go", []string{RuleAbsPath}, "/etc/nmb/nmb.conf is an input of containsToken, never opened (INT-1)"},
		{"tools/router/qemufwd/bucket.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"},
			"realClock is the PC relay's one real clock (QEMU's guestfwd runs it); the token bucket takes a clock, and its tests give a fake one (DIAG-1)"},
		{"tools/speccheck/hostile_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Since", RuleRealClock + ":time.After"},
			"measured compares the real time of hostile work with the same work on a harmless input, and bounds each run by its own limit (tier.RealDeadline lasts the whole test); a fake clock measures nothing (INT-1)"},
		{"internal/routerd/clocksync.go", []string{RuleRealClock + ":time.Now"},
			"systemClockSources is the production seam of the clock-sync decision: the ntpd marker's mtime is compared with CLOCK_REALTIME, the clock ntpd's hook wrote it with; its tests give a fixed time (FIX-clock)"},
		{"tools/router/ipktool/ntphotplug_test.go", []string{RuleExec, RuleGetenv + ":os.Getenv"},
			"TestNTPHotplugMarker sources a copy of the package's /etc/hotplug.d/ntp/90-nmbd with sh, as hotplug-call does, its marker moved into t.TempDir; PATH is passed on so sh finds rm and mv (FIX-clock)"},
		{"tools/speccheck/schema/bounds_test.go", []string{RuleRealClock + ":time.After"},
			"within bounds each of several runs in one test by its own real limit; tier.RealDeadline would last the whole test (INT-1)"},
	}, slices.Concat(rootHelperFiles(), realTierFiles(), realThingFiles())...)
}

// rootHelperFiles are the real program runners of the root helpers and services (GATE-5): each is
// the nil default of the package's Exec or Starter seam, which the tests replace; fixed absolute
// programs, argument lists, no shell, a fixed environment, bounded by the injected clock.
func rootHelperFiles() []FilePlace {
	const seam = "the real runner behind the package's Exec seam (tests pass a recording Exec): "
	return []FilePlace{
		{"internal/botact/machine.go", []string{RuleExec}, seam + "nmb-botact-apply runs systemctl for the bot's start, stop and restart"},
		{"internal/sysact/machine.go", []string{RuleExec}, seam + "nmb-sysact-apply runs systemctl, journalctl and the base's package manager in check mode"},
		{"internal/components/machine.go", []string{RuleExec}, seam + "nmb-components-apply runs systemctl, systemd-sysusers and the base's package manager"},
		{"internal/maint/system.go", []string{RuleExec}, seam + "nmb-maint-apply runs systemctl, timedatectl and journalctl"},
		{"internal/netd/wifi/station.go", []string{RuleExec}, "ExecStarter is the Starter seam's nil default: wpa_supplicant by absolute path with its own config; tests pass a fake starter"},
		{"internal/ovpn/svc/system.go", []string{RuleExec}, "System starts the pinned openvpn by absolute path with an argument list; the service's tests pass a fake runner"},
		{"tools/addoncheck/probe/main.go", []string{RuleExec + ":syscall.Exec"}, "the sandbox probe tries execve(/bin/true) to prove the add-on sandbox refuses it; it runs only inside that sandbox"},
		{"internal/addons/termcolor/decide.go", []string{RuleGetenv + ":os.Getenv"}, "System hands os.Getenv to Env as a function (NO_COLOR, TERM, COLORTERM); Decide's tests give their own"},
		{"cmd/nmb-collector/main.go", []string{RuleGetenv + ":os.Getenv"}, "main is the composition root: it reads NMB_COLLECTOR_DATA once into env; run's tests set the folder"},
		{"tools/terms-harness/main.go", []string{RuleRealClock + ":context.WithTimeout"}, "the harness bounds its one real dial attempt inside the sandbox under test; nothing to fake"},
	}
}

// relaxedForFile returns the rules relaxed for one file by AllowedFiles.
func relaxedForFile(name string) []string {
	var out []string
	for _, p := range AllowedFiles() {
		if p.File == name {
			out = append(out, p.Rules...)
		}
	}
	return out
}

// f00Rules are the rules F-00's tools are not held to.
func f00Rules() []string {
	return []string{RuleExec, RuleRealClock, RuleGetenv, RuleAbsPath, RuleTestMain}
}

// relaxedFor returns the rules relaxed for a file of the package folder dir, and the single
// names relaxed there as "rule:import/path.Name".
func relaxedFor(dir string, test bool) []string {
	var out []string
	for _, p := range Allowed() {
		if !p.covers(dir, test) {
			continue
		}
		out = append(out, p.Rules...)
	}
	for _, p := range AllowedNames() {
		if (Place{Dir: p.Dir, Kind: p.Kind}).covers(dir, test) {
			for _, n := range p.Names {
				out = append(out, p.Rule+":"+n)
			}
		}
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

// validateNames checks the single-name list as validatePlaces checks the places, and that each
// name is an import path and a name.
func validateNames(places []NamePlace) error {
	for _, p := range places {
		if err := validatePlaces([]Place{{Dir: p.Dir, Kind: p.Kind, Rules: []string{p.Rule}, Reason: p.Reason}}); err != nil {
			return err
		}
		if len(p.Names) == 0 {
			return fmt.Errorf("allowed names of %s: no name", p.Dir)
		}
		for _, n := range p.Names {
			if i := strings.LastIndexByte(n, '.'); i <= 0 || i == len(n)-1 {
				return fmt.Errorf("allowed names of %s: %q is not import/path.Name", p.Dir, n)
			}
		}
	}
	return nil
}

// printAllowed writes the list for the verifier (-allowed): the places, then the single names.
func printAllowed(places []Place, names []NamePlace) string {
	var b strings.Builder
	for _, p := range places {
		rules := strings.Join(p.Rules, ",")
		if rules == "" {
			rules = "none"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", p.Dir, p.Kind, rules, p.Reason)
	}
	for _, p := range names {
		fmt.Fprintf(&b, "%s\t%s\t%s for %s only\t%s\n", p.Dir, p.Kind, p.Rule, strings.Join(p.Names, ","), p.Reason)
	}
	return b.String()
}

// validateFiles checks the single-file list as validatePlaces checks the places, and that each
// entry names a file.
func validateFiles(places []FilePlace) error {
	for _, p := range places {
		if !strings.HasSuffix(p.File, ".go") {
			return fmt.Errorf("allowed file %q is not a Go file", p.File)
		}
		if err := validatePlaces([]Place{{Dir: p.File, Kind: KindBoth, Rules: p.Rules, Reason: p.Reason}}); err != nil {
			return err
		}
	}
	return nil
}

// printFiles writes the single-file list for the verifier (-allowed).
func printFiles(places []FilePlace) string {
	var b strings.Builder
	for _, p := range places {
		fmt.Fprintf(&b, "%s\tfile\t%s\t%s\n", p.File, strings.Join(p.Rules, ","), p.Reason)
	}
	return b.String()
}

// literalPlacesA and literalPlacesB are GATE-4's test places: addresses that carry meaning
// (RFC 1918 and RFC 6598 plans, netmasks, broadcast, fe80::, the classes a check refuses) and
// product path pins compared as strings, each with its reason.
func literalPlacesA() []Place {
	return []Place{
		{"cmd/nmb-collector", KindTest, []string{RuleLiteral}, "GATE-4: --from-address refuses a link-local address with a zone (fe80::1%eth0) as data; nothing is dialled"},
		{"internal/adblock/lists", KindTest, []string{RuleLiteral}, "GATE-4: list lines naming link-local, multicast, public and example.com targets are the data the parser must refuse or keep; nothing is resolved"},
		{"internal/adblock/serve", KindTest, []string{RuleLiteral}, "GATE-4: the client limit and query statistics key on private LAN clients (RFC 1918) and mapped forms (::ffff:) as data; served only on loopback"},
		{"internal/adblock/svc", KindTest, []string{RuleLiteral}, "GATE-4: local records and served LAN prefixes are private (RFC 1918) by rule, and the refused kinds (multicast, link-local, 198.51.101-105 outside the documentation /24) are data; nothing is dialled"},
		{"internal/adblock/upstream", KindTest, []string{RuleLiteral}, "GATE-4: a link-local upstream (fe80::1) is the data the upstream check refuses; nothing is dialled"},
		{"internal/addons/format", KindTest, []string{RuleLiteral}, "GATE-4: \"1.0.0.0\" is a four-part version string the format must refuse, not an address"},
		{"internal/addons/termcolor", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: url(http://x) is a colour value the check refuses and /dev/null is named in a message; nothing is fetched or opened"},
		{"internal/addons", KindTest, []string{RuleAbsPath}, "GATE-4: /etc/passwd is the target of a planted link the shipped-file check must not follow; never opened"},
		{"internal/addons/check", KindTest, []string{RuleAbsPath}, "GATE-4: the check socket's product path /run/nmb-addon-check/check.sock is compared as a pinned constant; never opened"},
		{"internal/bot/general", KindTest, []string{RuleLiteral}, "GATE-4: the Tailscale status shown in chat carries a CGNAT 100.64/10 address, a *.ts.net name and login.tailscale.com, the forms tailscaled reports; nothing is dialled"},
		{"internal/botact", KindTest, []string{RuleAbsPath}, "GATE-4: TestHarnessUnit (tier.Harness) reads its own /proc/self/status for its capabilities under the unit's sandbox"},
		{"internal/collector/pages", KindTest, []string{RuleLiteral}, "GATE-4: a LAN iPerf3 server (192.168.1.2, RFC 1918) must not be counted, and example.com origins are the cross-site Origin values the command page refuses; nothing is dialled"},
		{"internal/collector/settings", KindTest, []string{RuleAbsPath}, "GATE-4: /etc/passwd is the target of a planted link Load must refuse; never opened"},
		{"internal/components", KindTest, []string{RuleAbsPath}, "GATE-4: /etc is the target of a planted link the installer must refuse to follow; never opened or written"},
		{"internal/config/speedconf", KindTest, []string{RuleLiteral}, "GATE-4: gateway_ip values of two sections (a public one in [web], private RFC 1918 ones in [network]) show that only [network]'s last one is read; nothing is dialled"},
		{"internal/fulld", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: LAN, WireGuard, OpenVPN and Tailscale plans are private (RFC 1918) or CGNAT (RFC 6598) by product rule, with netmasks, broadcast and fe80:: forms; /run/tailscale/tailscaled.sock and /var/lib/nmbd are product path pins compared as strings; the LocalAPI fake makes a short folder under /tmp (MkdirTemp) to keep its Unix socket path under 108 bytes; nothing else is opened, nothing dialled"},
		{"internal/iperfpub", KindTest, []string{RuleLiteral}, "GATE-4: private and link-local addresses are the data the public-server list refuses; nothing is dialled"},
		{"internal/landev", KindTest, []string{RuleLiteral}, "GATE-4: LAN devices are private (RFC 1918) addresses with a Raspberry Pi vendor prefix (b8:27:eb) for the vendor lookup; nothing is dialled"},
		{"internal/maint", KindTest, []string{RuleAbsPath}, "GATE-4: product paths (/etc/nmb/*, /var/lib/nmbd, /var/lib/nmb-wg, /var, /var/log, /proc/sys/net/core/rmem_max) are pins of what reset and the disk view name, compared as strings; the tests work in t.TempDir"},
		{"internal/netd/dhcpc", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: DHCP sends to 255.255.255.255 by RFC 2131; the netns test sets rp_filter under /proc/sys of its own namespace bed"},
		{"internal/netd/firewall", KindTest, []string{RuleLiteral}, "GATE-4: the OpenVPN rules drop the private ranges (RFC 1918, fc00::/7) by name; nothing is dialled"},
		{"internal/netd/lan", KindTest, []string{RuleLiteral}, "GATE-4: the LAN plan and DHCP ranges are private (RFC 1918) by product rule, with network and broadcast addresses; nothing is dialled"},
		{"internal/netd/wan", KindTest, []string{RuleLiteral}, "GATE-4: netmasks (255.255.255.0, a non-contiguous 255.0.255.0) and broadcast are the static WAN values the config checks"},
		{"internal/netdsvc", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: LAN, share and VPN plans are private (RFC 1918) by product rule; MACs (zero, multicast 01:00:5e, vendor) are the classes the MAC check refuses; /sys/class/net/*/speed are names of fakesys files; nothing is dialled or opened on the host"},
	}
}

func literalPlacesB() []Place {
	return []Place{
		{"internal/ovpn", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: the server's tunnel nets are private (RFC 1918, fd42::/48 ULA) with netmasks, the pushed DNS servers are public by design (1.1.1.1, 2606:4700:4700::1111), a public net is the refused case; /run/nmb-ovpn and /var/lib/nmb-ovpn are product path pins written into the config text"},
		{"internal/ovpn/svc", KindTest, []string{RuleLiteral, RuleAbsPath}, "GATE-4: the tunnel and LAN nets are private (RFC 1918) and the DNS servers public by design; /run/nmb-ovpn/mgmt.sock and /etc/nmb/nmb.conf are product path pins; nothing is dialled"},
		{"internal/report/chart", KindTest, []string{RuleLiteral}, "GATE-4: www.w3.org is the SVG namespace URI the chart must carry; nothing is fetched"},
		{"internal/report/dossier", KindTest, []string{RuleLiteral}, "GATE-4: www.w3.org is the SVG namespace URI the dossier must carry; nothing is fetched"},
		{"internal/speed/cloudflare", KindTest, []string{RuleLiteral}, "GATE-4: the server address class vectors (private, CGNAT edges, link-local, ULA, public) and cloudflare.com are what the engine refuses or takes; nothing is dialled"},
		{"internal/speed/fastcom", KindTest, []string{RuleLiteral}, "GATE-4: the OCA target class vectors (private, CGNAT, link-local, multicast, ULA, public) are what the engine refuses or takes; nothing is dialled"},
		{"internal/speed/runner", KindTest, []string{RuleLiteral}, "GATE-4: the general build's target limits refuse private, CGNAT and link-local addresses and take public ones; the vectors are data; nothing is dialled"},
		{"internal/sysact", KindTest, []string{RuleLiteral}, "GATE-4: https://x is a malformed action URL the record must refuse; nothing is fetched"},
		{"internal/tailscale", KindTest, []string{RuleLiteral}, "GATE-4: tailscaled's status names CGNAT 100.64/10 and fd7a:115c:a1e0::/48 addresses, *.ts.net names, login.tailscale.com and advertised private routes; the vectors are its forms; nothing is dialled"},
		{"internal/web/api/adblock", KindTest, []string{RuleLiteral}, "GATE-4: query log and statistics refuse a client address (fe80::1, RFC 1918) where only a client code is taken"},
		{"internal/web/api/auto", KindTest, []string{RuleLiteral}, "GATE-4: a link-local iPerf3 host is refused and iperf.example.net is a taken host name, as data; nothing is dialled"},
		{"internal/web/api/backup", KindTest, []string{RuleLiteral}, "GATE-4: a private (RFC 1918) VPN net in the restored settings is data the area checks"},
		{"internal/web/api/boxinfo", KindTest, []string{RuleAbsPath}, "GATE-4: /etc/passwd is the target of a planted link the box view must not follow; never opened"},
		{"internal/web/api/config", KindTest, []string{RuleLiteral}, "GATE-4: iperf.example.net is a host value the settings area takes; nothing is dialled"},
		{"internal/web/api/events", KindTest, []string{RuleLiteral}, "GATE-4: v1.0.3.4 is a version string the update event refuses, not an address"},
		{"internal/web/api/iperf", KindTest, []string{RuleLiteral}, "GATE-4: a private (RFC 1918) server is the data the public-server route refuses"},
		{"internal/web/api/netmode", KindTest, []string{RuleLiteral}, "GATE-4: the LAN plan is private (RFC 1918, ULA) and MACs (zero, multicast, locally administered) are the classes the area refuses"},
		{"internal/web/api/ovpn", KindTest, []string{RuleLiteral}, "GATE-4: the tunnel net is private (RFC 1918) by product rule"},
		{"internal/web/api/terms", KindTest, []string{RuleLiteral}, "GATE-4: the speed services' own hosts (netztest.at, speedtest.net) are the pinned terms links the page shows; nothing is fetched"},
		{"internal/web/api/ts", KindTest, []string{RuleLiteral}, "GATE-4: tailscaled's forms (CGNAT address, *.ts.net name, login.tailscale.com) and a private route as data; nothing is dialled"},
		{"internal/web/server", KindTest, []string{RuleLiteral}, "GATE-4: the LAN-only and owner-net checks take RFC 1918 and CGNAT (RFC 6598) addresses and refuse their edges, benchmarking (198.18/15) and mapped forms; requests come over loopback or httptest"},
		{"internal/wg/svc", KindTest, []string{RuleLiteral}, "GATE-4: WireGuard tunnel and LAN nets are private (RFC 1918) by product rule"},
		{"netd/uplink", KindTest, []string{RuleLiteral}, "GATE-4: the uplink's gateway is private (RFC 1918) and its probe target a public DNS server by design; the probe is faked"},
		{"platform/linux/nft", KindTest, []string{RuleLiteral}, "GATE-4: rule expressions name private and link-local prefixes (RFC 1918, fc00::/7, fe80::/10) as set elements; only encoded, nothing is sent"},
		{"tools/general/fullprobe", KindTest, []string{RuleAbsPath}, "GATE-4: /etc/passwd is the target of a planted link the probe must not follow; never opened"},
	}
}

// realTierFiles are netns and harness tests (tier.Netns, tier.Harness): they drive a real kernel,
// real sockets or a real daemon, which a fake clock cannot move, so they wait in real time, each
// wait with its own limit. Each entry relaxes only the real-clock calls the file makes (GATE-5).
func realTierFiles() []FilePlace {
	const why = "waits, each with its own limit, for a real kernel, socket or daemon of its tier (GATE-5)"
	return []FilePlace{
		{"internal/adblock/serve/harness_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/adblock/svc/flood_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/fulld/uplink_netns_test.go", []string{RuleRealClock + ":time.Now"}, why},
		{"internal/netd/dhcpc/netns_test.go", []string{RuleRealClock + ":time.After", RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netd/dhcpd/netns_test.go", []string{RuleRealClock + ":time.NewTicker"}, why},
		{"internal/netd/firewall/flood_harness_test.go", []string{RuleRealClock + ":context.WithTimeout"}, why},
		{"internal/netd/firewall/flood_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/netd/firewall/ovpn_netns_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netd/pppoe/harness_test.go", []string{RuleRealClock + ":context.WithTimeout", RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netd/pppoe/netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/netd/wifi/harness_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/automode_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/dnstest_netns_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Since", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/failover_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/mdns_netns_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/usbup_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
		{"internal/netdsvc/wan_netns_test.go", []string{RuleRealClock + ":time.After"}, why},
		{"internal/oonisvc/harness_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Since", RuleRealClock + ":time.Sleep"}, why},
		{"internal/ovpn/svc/harness_test.go", []string{RuleRealClock + ":time.Now", RuleRealClock + ":time.Sleep"}, why},
		{"platform/linux/nft/flood_netns_test.go", []string{RuleRealClock + ":time.Sleep"}, why},
	}
}

// realThingFiles are tests whose subject is a real thing no fake stands for: a real program the
// test runs, a certificate's validity, a wildcard socket inside the netns bed (GATE-6). Each entry
// relaxes only the calls the file makes.
func realThingFiles() []FilePlace {
	return []FilePlace{
		{"internal/collector/server/interop_test.go", []string{RuleRealClock + ":time.Now"},
			"the self-signed certificate is checked by crypto/tls against the real time: its validity must start at the real now"},
		{"internal/netdsvc/mdns_netns_test.go", []string{RuleDial},
			"the mDNS answerer's peer joins 224.0.0.251 on 0.0.0.0:5353 inside the netns bed's own network namespace (a multicast group takes the wildcard); nothing leaves the bed"},
		{"internal/netd/firewall/ovpn_netns_test.go", []string{RuleExec, RuleGetenv + ":os.Getenv"},
			"T-NS-OVPN runs the host's real openvpn, named by absolute path in NMB_OPENVPN_BIN, in the bed's nodes for as long as the tunnel test lasts (Node.Exec waits for its end); not run without it"},
		{"internal/components/installer_test.go", []string{RuleExec, RuleGetenv + ":os.Getenv"},
			"the kit's install scripts are the code under test: bash runs them in a fake root, PATH puts the test's stubs before the system's"},
		{"internal/fulld/seccomp_tailscale_linux_test.go", []string{RuleGetenv + ":os.Getenv"},
			"the re-executed child under the seccomp filter reads the socket path its parent gave it with host.WithEnv"},
	}
}
