#!/usr/bin/env bash
# router:mem and the memory half of router:deps of tools/router/build.sh (package RT-1043b2a).
# The fault they guard: on the TL-WR1043ND v1 (24.9 MB of RAM for Linux, vm.overcommit_memory=0)
# the nmbd of RT-1043b2 died with SIGSEGV at exec, before its first instruction. Its writable
# LOAD segment was 79,776 bytes in the file and 33,770,064 bytes as memory: crypto/rand links
# crypto/internal/fips140/drbg, whose zero-filled array "memory" is 32 MiB (go1.27.4), and the
# kernel does not map more than the board has. router:size could not see it: zero-filled
# memory is no byte of the file.
#   deps       crypto/rand and crypto/internal/fips140/drbg are not among the packages of
#              go list -deps -tags router ./cmd/nmbd
#   size NMBD  ipktool memsize: no writable LOAD segment of NMBD, no LOAD segment and no sum
#              above the router's budget
# Every check is first shown what it must find: a planted program that calls crypto/rand (the
# fault itself) must be refused by both, a program without it must pass both, and the size
# rule must refuse the real nmbd with each limit one byte below nmbd's own figure.
# The script sets the router's build target itself (independent check of RT-1043b2a, m3): with
# the PC's own target, go list leaves out every file that is only in the mips build, and a
# crypto/rand import there passed unseen. A planted package with such a file shows it.
# Usage: tools/router/memory.sh deps | size NMBD   (run from the repository root by
#        tools/router/build.sh, which exports the result folder NMB_GATE_OUT and
#        NMB_GATE_JOBS).   Exit: 0 as wanted, 1 not, 2 usage.
set -euo pipefail
export LC_ALL=C
# The target of router:build, whatever the caller's environment says.
export GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0

readonly OUT=${NMB_GATE_OUT:?the result folder of tools/router/build.sh}
: "${NMB_GATE_JOBS:?}"
# Packages the router build must not link, for the memory they bring (whole import paths).
readonly MEMORY_DEPS='^(crypto/rand|crypto/internal/fips140/drbg)$'
# The budgets are ipktool's (tools/router/ipktool/memsize.go, with their reasons): the one
# place, because the image recipe applies the same rule to the package it builds from.
readonly ARCH_OPKG=mips_24kc

d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT

fail() {
	echo "$*"
	exit 1
}

# plants: programs outside the module, built for the router target like nmbd. fault calls
# crypto/rand for 16 bytes, which is all internal/statefile did; plain prints a line; tagged
# is a module of its own that prints a line and imports crypto/rand only in a file of the
# mips build.
plants() {
	mkdir -p -- "$d/fault" "$d/plain" "$d/tagged"
	# the repository's own go and toolchain lines: the plant is listed by the same toolchain
	{ printf 'module tagged\n'; grep -E '^(go|toolchain) ' go.mod; } >"$d/tagged/go.mod"
	cat >"$d/tagged/main.go" <<'PLANT'
package main

import "fmt"

func main() { fmt.Println("tagged") }
PLANT
	cat >"$d/tagged/rand_mips.go" <<'PLANT'
package main

import "crypto/rand"

func init() {
	var b [16]byte
	_, _ = rand.Read(b[:])
}
PLANT
	cat >"$d/fault/main.go" <<'PLANT'
package main

import (
	"crypto/rand"
	"fmt"
)

func main() {
	var b [16]byte
	_, err := rand.Read(b[:])
	fmt.Println(b, err)
}
PLANT
	cat >"$d/plain/main.go" <<'PLANT'
package main

import "fmt"

func main() { fmt.Println("plain") }
PLANT
}

# memory_deps LIST: the packages of LIST (one per line) that the rule keeps out.
memory_deps() { grep -E -- "$MEMORY_DEPS" <<<"$1" || true; }

step_deps() {
	local list bad
	plants
	list=$(go list -deps "$d/fault/main.go")
	bad=$(memory_deps "$list" | sort | tr '\n' ' ')
	[ "$bad" = 'crypto/internal/fips140/drbg crypto/rand ' ] || fail "the rule does not find both packages in the planted program: '$bad'"
	list=$(go list -deps "$d/plain/main.go")
	bad=$(memory_deps "$list")
	[ -z "$bad" ] || fail "the rule refuses a program that only prints a line: $bad"
	target_plant
	echo 'plants: the program calling crypto/rand is refused for both packages, the plain one passes, the import in a mips-only file is found'
	list=$(go list -deps -tags router ./cmd/nmbd)
	[ "$(wc -l <<<"$list")" -gt 20 ] || fail 'go list gave no package list of the router build'
	bad=$(memory_deps "$list")
	if [ -n "$bad" ]; then
		printf 'the router build links packages that bring the 32 MiB DRBG memory:\n%s\n' "$bad"
		go list -deps -tags router -f '{{.ImportPath}}: {{join .Imports " "}}' ./cmd/nmbd | grep -E ' crypto/rand( |$)' | sed 's/:.*/ imports crypto\/rand/' || true
		return 1
	fi
	echo 'the router build links neither crypto/rand nor crypto/internal/fips140/drbg'
}

# target_plant: the rule reads the packages of the router's target. The tagged plant imports
# crypto/rand only in rand_mips.go: it must be found here, and must not be among the packages
# of the amd64 build of the same plant (else the plant is not what it claims to be). The
# environment the caller had is not asked: the target was set at the top of this script.
target_plant() {
	local list bad
	[ "$(go env GOOS GOARCH GOMIPS | tr '\n' ' ')" = 'linux mips softfloat ' ] || fail "the build target is not the router's: $(go env GOOS GOARCH GOMIPS | tr '\n' ' ')"
	list=$(cd -- "$d/tagged" && go list -deps .)
	bad=$(memory_deps "$list" | sort | tr '\n' ' ')
	[ "$bad" = 'crypto/internal/fips140/drbg crypto/rand ' ] || fail "the rule does not find crypto/rand imported by a mips-only file: '$bad'"
	list=$(cd -- "$d/tagged" && GOARCH=amd64 go list -deps .)
	bad=$(memory_deps "$list")
	[ -z "$bad" ] || fail "the planted mips-only import is also in the amd64 build: $bad"
}

# memsize FILE [FLAG...]: the rule on one program, with the router's budget unless a flag
# names another.
memsize() {
	local file=$1
	shift
	"$OUT/bin/ipktool" memsize -in "$file" "$@"
}

# refused WHAT FILE [FLAG...]: the rule must refuse (exit 1, not a usage error).
refused() {
	local what=$1 rc=0
	shift
	memsize "$@" >"$d/refused.log" 2>&1 || rc=$?
	[ "$rc" -eq 1 ] || fail "the rule did not refuse $what (exit $rc): $(tr '\n' ' ' <"$d/refused.log")"
	grep -q 'over the budget' -- "$d/refused.log" || fail "the rule refused $what for another reason: $(tr '\n' ' ' <"$d/refused.log")"
}

step_size() {
	local bin=$1 lines writable largest sum
	local -a budget
	mkdir -p -- "$OUT/bin"
	env -u GOOS -u GOARCH -u GOMIPS go build -o "$OUT/bin/ipktool" ./tools/router/ipktool
	plants
	go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$d/fault.bin" "$d/fault/main.go"
	go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$d/plain.bin" "$d/plain/main.go"
	refused 'the planted program calling crypto/rand' "$d/fault.bin"
	grep -q '(writable)' -- "$d/refused.log" || fail 'the planted program was not refused for its writable segment'
	memsize "$d/plain.bin" >/dev/null || fail 'the rule refuses a program that only prints a line'
	lines=$(memsize "$bin") || {
		printf '%s\n' "$lines"
		return 1
	}
	printf '%s\n' "$lines"
	writable=$(awk -F '\t' '$1 == "load" && $3 == "writable" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' <<<"$lines")
	largest=$(awk -F '\t' '$1 == "load" && $2 != "sum" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' <<<"$lines")
	sum=$(awk -F '\t' '$1 == "load" && $2 == "sum" { print $4 }' <<<"$lines")
	read -r -a budget < <(awk -F '\t' '$1 == "budget" { print $3, $5, $7 }' <<<"$lines")
	if [ "$writable" -le 0 ] || [ "$largest" -le 0 ] || [ "${sum:-0}" -le 0 ] || [ "${#budget[@]}" -ne 3 ]; then
		fail "no figures read from the rule's output"
	fi
	refused 'nmbd with the writable limit one byte below its own' "$bin" -max-writable "$((writable - 1))"
	refused 'nmbd with the segment limit one byte below its own' "$bin" -max-writable "$largest" -max-load "$((largest - 1))"
	refused 'nmbd with the sum limit one byte below its own' "$bin" -max-sum "$((sum - 1))"
	echo 'plants: the program calling crypto/rand is refused for its writable segment, the plain one passes, nmbd is refused one byte below each of its figures'
	{
		printf 'router-%s\tload-writable\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$writable" "${budget[0]}"
		printf 'router-%s\tload-largest\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$largest" "${budget[1]}"
		printf 'router-%s\tload-sum\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$sum" "${budget[2]}"
	} >>"$OUT/router-sizes.tsv"
	tail -n 3 -- "$OUT/router-sizes.tsv"
}

case "${1:-}" in
deps) step_deps ;;
size) step_size "${2:?the built nmbd}" ;;
*)
	echo 'usage: tools/router/memory.sh deps | size NMBD' >&2
	exit 2
	;;
esac
