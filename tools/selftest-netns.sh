# shellcheck shell=bash
# The gate self-test's cases for the namespace tier (brief F-06 5.4, 5.10 point 1; F-06b review
# round 1), sourced by tools/gate-selftest.sh, which defines copy_repo, expect and plant.
set -euo pipefail

# plant_netns DIR NAME BODY: a netns test in the probe package whose bed runs BODY.
plant_netns() {
	plant "$1" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$1" "internal/selftestprobe/$2_test.go" <<GO
package selftestprobe

import (
	"os"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

var _ = os.WriteFile

func Test$2(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		$3
	})
}
GO
}

# hostcheck: a namespace run that changes the PC beyond the module side effect of brief F-06
# 5.4.4 fails (review round 1 of F-06b: any change used to pass as "accepted"). Planted: the copy's
# nmb_host_facts reports a new interface v0 on its second call, as a cable end that leaked into the
# PC's namespace would. Then the comparison alone: the accepted side effect passes, box mode
# accepts no change, and an interface that went away fails.
case_hostcheck() {
	local d
	d=$(copy_repo hostcheck)
	cat >>"$d/tools/lib.sh" <<'SH'
nmb_host_facts() {
	if [ -e "$NMB_OUT/.planted-host-facts" ]; then
		printf 'interface lo\ninterface v0\n'
	else
		: >"$NMB_OUT/.planted-host-facts"
		printf 'interface lo\n'
	fi
}
SH
	expect fail "not the side effect brief F-06 5.4.4 accepts: + interface v0" "$d" tools/test.sh N
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect 0 "accepted side effect of brief F-06 5.4.4 during run N: interface dummy0,module dummy" "$d" bash -c \
		'. tools/lib.sh; nmb_host_check N "interface lo" "$(printf "interface dummy0\ninterface lo\nmodule dummy")"'
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect 1 "during run N-box, not the side effect brief F-06 5.4.4 accepts: + module dummy" "$d" bash -c \
		'. tools/lib.sh; nmb_host_check N-box "interface lo" "$(printf "interface lo\nmodule dummy")"'
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect 1 "accepts: - interface eth9" "$d" bash -c \
		'. tools/lib.sh; nmb_host_check N "$(printf "interface eth9\ninterface lo")" "interface lo"'
}

# netnsfail: a netns test whose bed fails makes run N fail.
case_netnsfail() {
	local d
	d=$(copy_repo netnsfail)
	plant_netns "$d" PlantedBedFails 't.Fatal("planted failure in a bed")'
	expect fail "failed in run netns: nmb/internal/selftestprobe TestPlantedBedFails" "$d" tools/test.sh N
}

# netnsnotrun: in run N on the PC, a netns test that ends "not run" for a reason the run does not
# accept (here a Users bed's newuidmap refusal) fails run N: the PC has what the tier needs, so
# such a not-run is a fault of the code (F-06b review round 2).
case_netnsnotrun() {
	local d
	d=$(copy_repo netnsnotrun)
	plant_netns "$d" PlantedNotRun 'tier.NotRun(t, tier.TierNetns, "users", tier.ReasonNewuidmapRefused, "planted")'
	expect fail "TestPlantedNotRun did not run (newuidmap-write-refused-eperm: planted); run netns accepts only knob-unset" "$d" tools/test.sh N
}

# netnssubnotrun: a subtest that ends "not run" inside a bed makes its test not run, never a pass,
# and in run N that fails the run (brief F-06 5.7.3; F-06b review round 2).
case_netnssubnotrun() {
	local d
	d=$(copy_repo netnssubnotrun)
	plant_netns "$d" PlantedSubNotRun 't.Run("case", func(t *testing.T) { tier.NotRun(t, tier.TierNetns, "-", tier.ReasonModuleNotLoaded, "planted") })'
	expect fail "TestPlantedSubNotRun did not run (module-not-loaded: subtest TestPlantedSubNotRun/case: planted)" "$d" tools/test.sh N
}

# bedleftover: a process of a bed that outlives its test fails the run (brief F-06 5.4.7). Planted:
# the copy's beds lose their PID namespace (and its proc), so a program a bed leaves in the
# background outlives it; the copy's test that would hang without it (life_test.go) is left out.
case_bedleftover() {
	local d
	d=$(copy_repo bedleftover)
	sed -i 's/ | unix.CLONE_NEWPID$//' "$d/internal/testbed/netns/start.go"
	sed -i '/unix.Mount("proc", "\/proc"/,+2d' "$d/internal/testbed/netns/bed.go"
	rm -f -- "$d/internal/testbed/netns/life_test.go"
	plant_netns "$d" PlantedLeftover 'b.Main().Exec("/bin/sh", "-c", "/bin/sleep 120 </dev/null >/dev/null 2>&1 &")'
	expect fail "processes of its beds running, now killed" "$d" tools/test.sh N
}

# usersbedkilled: a Users bed (two execve, the second with a credential change) and everything it
# started end when its test process is killed (SIGKILL) or times out (brief F-06 5.4.7; F-06b
# narrow round 2026-11-18: the second execve cleared the bed's parent-death signal, so such a bed
# outlived its test). Planted: a Users-bed test whose bed leaves a tagged shell running in the
# background and then blocks for ever. The test binary runs as run N runs it, with a token of its
# own; once the tagged shell is there, the binary is killed, or runs into its -test.timeout. Then
# every process with the token must be gone within 10 s; nmb_bed_leftovers names, kills and fails
# on any that is left. No copy of the bed code is changed: the case passes only with the fix.
case_usersbedkilled() {
	local d bin how
	d=$(copy_repo usersbedkilled)
	plant "$d" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$d" internal/selftestprobe/usershang_test.go <<'GO'
package selftestprobe

import (
	"syscall"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

func TestPlantedUsersHang(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		res := b.Main().Exec("/bin/sh", "-c", "/bin/sh -c '/bin/sleep 3600; : nmb-planted-users-orphan' </dev/null >/dev/null 2>&1 &")
		if !res.Passed() {
			t.Fatalf("starting the shell: exit %d %v %s", res.ExitCode, res.Err, res.Output)
		}
		var p [2]int
		if err := syscall.Pipe(p[:]); err != nil {
			t.Fatal(err)
		}
		var buf [1]byte
		_, err := syscall.Read(p[0], buf[:]) // blocks: this process holds the write end and never writes
		t.Fatalf("the read returned: %v", err)
	}, netns.Users(2))
}
GO
	bin="$d.planted.test"
	(cd -- "$d" && GOPROXY=off GOFLAGS=-mod=readonly go test -c -o "$bin" ./internal/selftestprobe)
	for how in kill timeout; do
		users_bed_ends "$d" "$bin" "$how"
	done
}

# users_bed_ends DIR BIN HOW: one run of case_usersbedkilled (HOW is kill or timeout).
users_bed_ends() {
	local d=$1 bin=$2 how=$3 runid pid rc=0 i out
	runid="selftest-usersbedkilled-$how-$$"
	out="$d.$how.out"
	mkdir -p -- "$d.$how/home" "$d.$how/tmp"
	(cd -- "$d" && exec env HOME="$d.$how/home" TMPDIR="$d.$how/tmp" NMB_TESTBED_TIERS=netns \
		"NMB_GATE_BED_RUN=$runid" "$bin" -test.run '^TestPlantedUsersHang$' -test.v -test.timeout=30s) >"$out" 2>&1 &
	pid=$!
	for ((i = 0; i < 300; i++)); do
		[ -z "$(token_pids "$runid" nmb-planted-users-orphan)" ] || break
		sleep 0.2
	done
	if [ -z "$(token_pids "$runid" nmb-planted-users-orphan)" ]; then
		kill -KILL "$pid" 2>/dev/null || true
		wait "$pid" || true
		nmb_bed_leftovers "usersbedkilled-$how" "$runid" || true
		printf 'case usersbedkilled %s: the planted bed never started its shell\n' "$how"
		tail -n 30 -- "$out"
		return 1
	fi
	[ "$how" = timeout ] || kill -KILL "$pid"
	wait "$pid" || rc=$?
	if [ "$how" = timeout ] && { [ "$rc" -ne 2 ] || ! grep -qF "panic: test timed out after 30s" "$out"; }; then
		printf 'case usersbedkilled timeout: rc %s, want 2 with the timeout panic\n' "$rc"
		tail -n 30 -- "$out"
		return 1
	fi
	for ((i = 0; i < 50; i++)); do
		[ -n "$(token_pids "$runid" "")" ] || break
		sleep 0.2
	done
	printf 'case usersbedkilled %s: test process rc %s, %s checks of 0.2 s, processes with the runid then: [%s]; ' "$how" "$rc" "$i" \
		"$(token_pids "$runid" "" | tr '\n' ' ')"
	nmb_bed_leftovers "usersbedkilled-$how" "$runid"
}

# token_pids TOKEN TEXT: the pids of the processes whose environment holds NMB_GATE_BED_RUN=TOKEN
# and whose command line holds TEXT (any, when TEXT is empty). grep reads all its input (no -q),
# so no writer of the pipe dies of SIGPIPE under pipefail.
token_pids() {
	local p
	for p in /proc/[0-9]*; do
		case "${p#/proc/}" in
		"$$" | "$BASHPID") continue ;;
		esac
		{ tr '\0' '\n' <"$p/environ"; } 2>/dev/null | grep -xF -- "NMB_GATE_BED_RUN=$1" >/dev/null || continue
		{ tr '\0' ' ' <"$p/cmdline"; } 2>/dev/null | grep -F -- "$2" >/dev/null || continue
		printf '%s\n' "${p#/proc/}"
	done
}

# netnsarmfail: run N-arm fails when its ARM test does not pass (F-06b review round 2: nothing
# planted a fault for its own check). Planted: the copy's probe exits 3 at once. Without binfmt
# handlers with the F flag the step is "not run" with rc 0, and the case checks that label.
case_netnsarmfail() {
	local d h ready=1
	d=$(copy_repo netnsarmfail)
	sed -i 's/^func main() { os.Exit(run(os.Args\[1:\], os.Stdout, os.Stderr)) }$/func main() { os.Exit(3) }/' \
		"$d/internal/testbed/netns/armprobe/main.go"
	grep -q '^func main() { os.Exit(3) }$' "$d/internal/testbed/netns/armprobe/main.go"
	for h in qemu-aarch64 qemu-arm; do
		grep -qx enabled "/proc/sys/fs/binfmt_misc/$h" 2>/dev/null &&
			grep -qE '^flags: .*F' "/proc/sys/fs/binfmt_misc/$h" || ready=0
	done
	if [ "$ready" -eq 1 ]; then
		expect fail "run N-arm: TestArmBinaryInHostMadeNamespace did not pass" "$d" tools/test.sh N-arm
	else
		expect 0 "not-run" "$d" tools/test.sh N-arm
	fi
}

# netnsnoresult: a netns test that run N lists but that has no result (here it is not compiled
# on amd64) makes run N fail (tierreport's backstop, brief F-06 5.4.1 (c)).
case_netnsnoresult() {
	local d
	d=$(copy_repo netnsnoresult)
	plant_netns "$d" PlantedNoResult ''
	sed -i '1i //go:build arm64\n' "$d/internal/selftestprobe/PlantedNoResult_test.go"
	expect fail "TestPlantedNoResult declares the netns tier but has no result" "$d" tools/test.sh N
}

# netnsunlisted: a netns test that declares its tier through a helper is not in hermeticcheck's
# list, so run N would never run it; run B finds its run-time declaration (review round 1 of F-06b).
case_netnsunlisted() {
	local d
	d=$(copy_repo netnsunlisted)
	plant "$d" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$d" internal/selftestprobe/unlisted_test.go <<'GO'
package selftestprobe

import (
	"testing"

	"nmb/internal/testbed/tier"
)

func needNetns(t *testing.T) { tier.Need(t, tier.Netns) }

func TestPlantedUnlisted(t *testing.T) {
	needNetns(t)
	t.Fatal("planted: this must never run")
}
GO
	expect fail "TestPlantedUnlisted declared the netns tier at run time, but hermeticcheck -list-tier netns does not list it" "$d" tools/test.sh B
}

# netnswrites: a netns test that writes into the repository from its bed fails run N (F-00's
# "repository unchanged" check is kept for run N, brief F-06 5.10 point 1).
case_netnswrites() {
	local d
	d=$(copy_repo netnswrites)
	plant_netns "$d" PlantedBedWrites 'if err := os.WriteFile("planted-by-bed.txt", []byte("x"), 0o600); err != nil { t.Fatal(err) }'
	expect fail "the tests changed the repository" "$d" tools/test.sh N
}

# boxnobed: without tier.Feature("box") on the namespace tier's own tests, box mode runs no bed,
# which run N-box refuses (review round 1 of F-06b: the box-mode proof ran zero beds).
case_boxnobed() {
	local d
	d=$(copy_repo boxnobed)
	grep -rlZ --include='*_test.go' 'tier.Feature("box")' "$d" | xargs -0 sed -i 's/, tier.Feature("box")//'
	expect fail "box mode made no bed" "$d" tools/test.sh N
}

# callerknobs: the test bed's variables from the caller's shell are dropped with a note, so no
# profile line changes what a run tests (docs/DEVELOPMENT.md); the probe fails if one arrives.
case_callerknobs() {
	local d
	d=$(copy_repo callerknobs)
	plant "$d" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$d" internal/selftestprobe/knobs_test.go <<'GO'
package selftestprobe

import (
	"os"
	"testing"
)

func TestPlantedNoCallerKnobs(t *testing.T) {
	for _, k := range []string{"NMB_TESTBED_ON_BOX", "NMB_TESTBED_ALLOW_MODULE_LOAD", "NMB_TESTBED_ARM_PROBES", "NMB_TESTBED_NETNS", "NMB_TESTBED_NETNS_ROLE"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s=%s reached the test", k, v)
		}
	}
}
GO
	expect 0 "NMB_TESTBED_ARM_PROBES=/planted from the caller is ignored" "$d" env NMB_TESTBED_ON_BOX=1 \
		NMB_TESTBED_ALLOW_MODULE_LOAD=1 NMB_TESTBED_ARM_PROBES=/planted NMB_TESTBED_NETNS=planted \
		NMB_TESTBED_NETNS_ROLE=planted tools/test.sh B
}

# offlinen: run N is refused inside the offline namespace (brief F-06 5.4.1: newuidmap is refused
# there, and the bed's isolation replaces the wrapper's).
case_offlinen() {
	local d
	d=$(copy_repo offlinen)
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect 2 "start outside the offline namespace" "$d" bash -c '. tools/lib.sh; nmb_offline env NMB_IN_OFFLINE=1 tools/test.sh N'
}

# listerror: when hermeticcheck -list-tier cannot read the source, run N fails with its message.
case_listerror() {
	local d
	d=$(copy_repo listerror)
	plant "$d" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$d" internal/selftestprobe/planted_syntax_test.go <<<'package selftestprobe
func TestPlanted( {'
	expect fail "planted_syntax_test.go" "$d" tools/test.sh N
}
