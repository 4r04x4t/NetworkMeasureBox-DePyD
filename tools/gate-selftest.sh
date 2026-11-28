#!/usr/bin/env bash
# Proves that the gate can fail (brief F-00 4.7): on throw-away copies of the repository (never on
# this work tree), each planted fault must make its step fail, and the clean copy must pass.
# Usage: tools/gate-selftest.sh [CASE...]
# Cases: clean offlinevar gofmt nesting gosec depcheck email testfail testwrites testwritesignored
#        root summary matrix pipe register leftover tierline testonly hermeticcheck hostcheck
#        netnsfail netnsnoresult netnsunlisted netnswrites boxnobed callerknobs offlinen listerror
#        netnsnotrun netnssubnotrun bedleftover usersbedkilled netnsarmfail
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tools/selftest-netns.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/selftest-netns.sh"
nmb_init

WORK=$(mktemp -d)
trap 'rm -rf -- "$WORK"' EXIT

# copy_repo NAME: a copy of every tracked and untracked (not ignored) file, as a new git
# repository with one commit; prints its folder.
copy_repo() {
	local dest="$WORK/$1" list="$WORK/$1.files"
	nmb_files . >"$list"
	mkdir -p -- "$dest"
	xargs -0 -a "$list" cp --parents -P -t "$dest" --
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -C "$dest" init -q -b main
	git -C "$dest" add -A
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -C "$dest" -c user.name=selftest \
		-c user.email=selftest@example.com commit -q -m "gate self-test copy"
	printf '%s\n' "$dest"
}

# expect WANT MARKER DIR COMMAND...: runs COMMAND in the copy DIR; WANT is 0, 2 or "fail"
# (any non-zero code); the output must contain MARKER.
expect() {
	local want=$1 marker=$2 dir=$3 rc=0 ok=1
	shift 3
	local out
	out="$dir.$(date +%s%N).out"
	(cd -- "$dir" && env -u NMB_GATE_OUT -u NMB_IN_OFFLINE "$@") >"$out" 2>&1 || rc=$?
	case "$want" in
	fail) [ "$rc" -ne 0 ] || ok=0 ;;
	*) [ "$rc" -eq "$want" ] || ok=0 ;;
	esac
	grep -qF -- "$marker" "$out" || ok=0
	printf 'case %s: rc %s (want %s), marker "%s" %s\n' "$*" "$rc" "$want" "$marker" \
		"$(if grep -qF -- "$marker" "$out"; then echo found; else echo missing; fi)"
	if [ "$ok" -ne 1 ]; then
		tail -n 30 -- "$out"
		return 1
	fi
}

plant() {
	mkdir -p -- "$(dirname -- "$1/$2")"
	cat >"$1/$2"
}

# plant_probe DIR: a test that fails unless it runs hermetic, offline (loopback only) and not as root.
plant_probe() {
	plant "$1" internal/selftestprobe/probe.go <<'GO'
// Package selftestprobe exists only in the gate self-test copy.
package selftestprobe
GO
	plant "$d" internal/selftestprobe/probe_test.go <<'GO'
package selftestprobe

import (
	"net"
	"os"
	"regexp"
	"testing"
)

// goTestRoot is the per-process folder (t<digits>) that the testing package of another test
// binary of the same go test run makes in the shared TMPDIR for t.TempDir; run B runs packages
// in parallel, so one may exist while this test looks. It is removed when that binary ends
// (nmb_hermetic's leftover check sees it if not); anything else in TMPDIR, and anything in
// HOME, fails.
var goTestRoot = regexp.MustCompile(`^t[0-9]+$`)

func TestHermetic(t *testing.T) {
	for _, dir := range []string{os.Getenv("HOME"), os.TempDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Errorf("%s: %v", dir, err)
		}
		for _, e := range entries {
			if dir == os.Getenv("HOME") || !e.IsDir() || !goTestRoot.MatchString(e.Name()) {
				t.Errorf("%s: unexpected entry %s", dir, e.Name())
			}
		}
	}
	ifs, err := net.Interfaces()
	if err != nil || len(ifs) != 1 || ifs[0].Name != "lo" {
		t.Errorf("interfaces %v, %v: want loopback only", ifs, err)
	}
	if os.Getuid() == 0 {
		t.Errorf("tests run as root")
	}
}
GO
}

# plant_tier_probe DIR: a test that declares the namespace tier and does nothing else, so run N
# lists it, runs it and finds its NMB-TIER line (outside run N it is skipped as not run).
plant_tier_probe() {
	plant "$1" internal/selftestprobe/tier_test.go <<'GO'
package selftestprobe

import (
	"testing"

	"nmb/internal/testbed/tier"
)

func TestPlantedNetnsTier(t *testing.T) {
	tier.Need(t, tier.Netns)
}
GO
}

case_clean() {
	local d
	d=$(copy_repo clean)
	expect 0 "analyse:hermeticcheck" "$d" tools/analyse.sh hermeticcheck
	plant_probe "$d"
	plant_tier_probe "$d"
	expect 0 "run N: packages with netns tests:" "$d" tools/test.sh N B
	expect 0 "analyse:scriptrules" "$d" tools/analyse.sh gofmt cleancode scriptrules gosec
	expect 0 "scan:tree" "$d" tools/scan.sh tree
	expect 0 "deps:depcheck" "$d" tools/deps.sh
	expect 0 "build:sizes" "$d" tools/build-matrix.sh linux-arm64
	expect 0 "register:check" "$d" tools/register.sh check
}

# offlinevar: NMB_IN_OFFLINE=1 passed in from outside the namespace must not skip it (the probe
# sees the network interfaces of the PC and fails if it does).
case_offlinevar() {
	local d
	d=$(copy_repo offlinevar)
	plant_probe "$d"
	expect 0 "was inherited, but this process has a network interface" "$d" env NMB_IN_OFFLINE=1 tools/test.sh B
}

case_gofmt() {
	local d
	d=$(copy_repo gofmt)
	printf 'package buildinfo\nfunc  planted( ) {}\n' >"$d/internal/buildinfo/planted.go"
	expect fail "not gofmt-formatted" "$d" tools/analyse.sh gofmt
}

case_nesting() {
	local d
	d=$(copy_repo nesting)
	plant "$d" internal/buildinfo/planted.go <<'GO'
package buildinfo

func planted(x int) int {
	if x > 0 {
		if x > 1 {
			if x > 2 {
				if x > 3 {
					return 4
				}
			}
		}
	}
	return 0
}
GO
	expect fail "nesting planted" "$d" tools/analyse.sh cleancode
	rm -f -- "$d/internal/buildinfo/planted.go"
	plant "$d" internal/buildinfo/planted.go <<'GO'
package buildinfo

// Planted is a table of handlers; the literal inside it nests four levels.
var Planted = map[string]func(int) int{"a": func(x int) int {
	if x > 0 {
		if x > 1 {
			if x > 2 {
				if x > 3 {
					return 4
				}
			}
		}
	}
	return 0
}}
GO
	expect fail "nesting Planted (literal inside)" "$d" tools/analyse.sh cleancode
}

case_gosec() {
	local d
	d=$(copy_repo gosec)
	plant "$d" internal/buildinfo/planted.go <<'GO'
package buildinfo

import (
	"os"
	"os/exec"
)

// Planted runs a shell with an argument and reads a file named by the caller.
func Planted(arg, path string) ([]byte, error) {
	if err := exec.Command("sh", "-c", arg).Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
GO
	expect fail "G204" "$d" tools/analyse.sh gosec
}

case_depcheck() {
	local d
	d=$(copy_repo depcheck)
	plant "$d" third_party/plantedmod/go.mod <<<'module example.com/plantedmod'
	plant "$d" third_party/plantedmod/LICENSE <<<'Permission is granted.'
	plant "$d" third_party/plantedmod/planted.go <<<'package plantedmod'
	printf '\nrequire example.com/plantedmod v0.0.0\n\nreplace example.com/plantedmod => ./third_party/plantedmod\n' >>"$d/go.mod"
	expect fail "example.com/plantedmod v0.0.0 is not in docs/DEPENDENCIES.md" "$d" tools/deps.sh depcheck
}

case_email() {
	local d
	d=$(copy_repo email)
	printf 'contact: %s%s%s\n' 'jane.roe' '@' 'mailhost.net' >"$d/docs/planted.txt"
	expect fail "docs/planted.txt:1:10: email:" "$d" tools/scan.sh tree
}

case_testfail() {
	local d
	d=$(copy_repo testfail)
	printf 'package buildinfo\n\nimport "testing"\n\nfunc TestPlanted(t *testing.T) { t.Fatal("planted") }\n' \
		>"$d/internal/buildinfo/planted_test.go"
	expect fail "FAIL" "$d" tools/test.sh B
}

case_testwrites() {
	local d
	d=$(copy_repo testwrites)
	plant "$d" internal/buildinfo/planted_test.go <<'GO'
package buildinfo

import (
	"os"
	"testing"
)

func TestPlantedWrite(t *testing.T) {
	if err := os.WriteFile("planted-by-test.txt", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}
GO
	expect fail "the tests changed the repository" "$d" tools/test.sh B
}

# testwritesignored: a write into an ignored folder (build/) is a change of the repository too.
case_testwritesignored() {
	local d
	d=$(copy_repo testwritesignored)
	plant "$d" internal/buildinfo/planted_test.go <<'GO'
package buildinfo

import (
	"os"
	"testing"
)

func TestPlantedIgnoredWrite(t *testing.T) {
	if err := os.WriteFile("../../build/planted-by-test.txt", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}
GO
	expect fail "build/planted-by-test.txt" "$d" tools/test.sh B
}

case_root() {
	local d
	d=$(copy_repo root)
	unshare -r true || {
		printf 'cannot make a user namespace to test the refusal\n'
		return 1
	}
	expect 2 "refuses to run as root" "$d" unshare -r tools/test.sh B
}

case_summary() {
	local d
	d=$(copy_repo summary)
	# shellcheck disable=SC2016 # expanded by the inner bash
	expect 1 "1 of 2 steps failed" "$d" bash -c 'set -euo pipefail; . tools/lib.sh; nmb_init
		nmb_run_step planted-fail here false; nmb_run_step planted-pass here true; nmb_finish'
}

case_matrix() {
	local d
	d=$(copy_repo matrix)
	printf '//go:build amd64\n\npackage buildinfo\n\nfunc onlyAMD64() int { return 1 }\n' >"$d/internal/buildinfo/planted_amd64.go"
	printf 'package buildinfo\n\nvar _ = onlyAMD64()\n' >"$d/internal/buildinfo/planted.go"
	expect fail "undefined: onlyAMD64" "$d" tools/build-matrix.sh linux-arm64
}

case_pipe() {
	local d
	d=$(copy_repo pipe)
	printf 'go version %s tail -n 1\n' '|' >>"$d/tools/build-matrix.sh"
	expect fail "a pipe to tail or tee" "$d" tools/analyse.sh scriptrules
}

# register: a requirement id defined twice in the copy's register must fail the register step.
case_register() {
	local d
	d=$(copy_repo register)
	sed -i '/^| REQ-CL-0001 |/{p;}' "$d/docs/requirements/parts/changelog.md"
	expect fail "FAIL: REQ-CL-0001 defined twice" "$d" tools/register.sh check
}

# leftover: a test binary without host.Main that leaves a file in the run's HOME fails the run
# (nmb_hermetic, fault KF-0290, brief F-06 5.2.2 point 3).
case_leftover() {
	local d
	d=$(copy_repo leftover)
	plant "$d" internal/selftestleftover/leftover.go <<<'package selftestleftover'
	plant "$d" internal/selftestleftover/leftover_test.go <<'GO'
package selftestleftover

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlantedLeftover(t *testing.T) {
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "planted-leftover.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}
GO
	expect fail "the run left files in its HOME" "$d" tools/test.sh B
}

# tierline: a test that run N lists but that ran without its NMB-TIER netns line fails run N
# (brief F-06 5.4.1 (c)); this one drops the line by wrapping its testing.TB.
case_tierline() {
	local d
	d=$(copy_repo tierline)
	plant "$d" internal/selftestprobe/probe.go <<<'package selftestprobe'
	plant "$d" internal/selftestprobe/quiet_test.go <<'GO'
package selftestprobe

import (
	"testing"

	"nmb/internal/testbed/tier"
)

// quiet drops the test's log lines, and with them the NMB-TIER line of tier.Need.
type quiet struct{ testing.TB }

func (quiet) Logf(string, ...any) {}

func TestPlantedNoTierLine(t *testing.T) {
	tier.Need(quiet{t}, tier.Netns)
}
GO
	expect fail "ran without its NMB-TIER netns line" "$d" tools/test.sh N
}

# testonly: nmbd linking a module that docs/DEPENDENCIES.md lists "test only" fails the build
# matrix (brief F-06 5.10 point 8).
case_testonly() {
	local d row
	d=$(copy_repo testonly)
	plant "$d" third_party/plantedtestonly/go.mod <<<'module example.com/plantedtestonly'
	plant "$d" third_party/plantedtestonly/LICENSE <<<'Permission is granted.'
	plant "$d" third_party/plantedtestonly/planted.go <<<$'// Package plantedtestonly exists only in the gate self-test copy.\npackage plantedtestonly\n\n// Mark is linked into nmbd.\nvar Mark = 1'
	printf '\nrequire example.com/plantedtestonly v0.0.0\n\nreplace example.com/plantedtestonly => ./third_party/plantedtestonly\n' >>"$d/go.mod"
	printf 'package main\n\nimport "example.com/plantedtestonly"\n\nvar _ = plantedtestonly.Mark\n' >"$d/cmd/nmbd/planted.go"
	row="| Planted test-only module | module | \`example.com/plantedtestonly\` | \`v0.0.0\` | MIT | https://example.com | test only | \`$(printf '%064d' 0)\` | F-06 | 2026-11-12 |"
	sed -i "/^| Go toolchain and standard library |/a $row" "$d/docs/DEPENDENCIES.md"
	expect fail 'listed "test only", but dist/linux-amd64/nmbd links it' "$d" tools/build-matrix.sh linux-amd64
}

# hermeticcheck: a test that reads the real clock fails the analysis (brief F-06 5.8).
case_hermeticcheck() {
	local d
	d=$(copy_repo hermeticcheck)
	plant "$d" internal/buildinfo/planted_test.go <<'GO'
package buildinfo

import (
	"testing"
	"time"
)

func TestPlantedRealClock(t *testing.T) {
	if time.Now().IsZero() {
		t.Fatal("zero time")
	}
}
GO
	expect fail "internal/buildinfo/planted_test.go:9: realclock" "$d" tools/analyse.sh hermeticcheck
}

all=(clean offlinevar gofmt nesting gosec depcheck email testfail testwrites testwritesignored root summary matrix pipe register
	leftover tierline testonly hermeticcheck hostcheck netnsfail netnsnoresult netnsunlisted netnswrites boxnobed callerknobs
	offlinen listerror netnsnotrun netnssubnotrun bedleftover usersbedkilled netnsarmfail)
cases=("$@")
[ "${#cases[@]}" -gt 0 ] || cases=("${all[@]}")
for c in "${cases[@]}"; do
	case " ${all[*]} " in
	*" $c "*) nmb_run_step "selftest:$c" "PC, copy of the repository" "case_$c" ;;
	*) nmb_die "unknown case $c" ;;
	esac
done
nmb_finish
