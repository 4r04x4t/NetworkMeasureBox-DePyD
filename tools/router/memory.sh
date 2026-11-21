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
#   size NMBD  ipktool memsize: no writable LOAD segment of NMBD above BUDGET_WRITABLE, no LOAD
#              segment above BUDGET_LOAD, all together at most BUDGET_SUM
# Every check is first shown what it must find: a planted program that calls crypto/rand (the
# fault itself) must be refused by both, a program without it must pass both, and the size
# rule must refuse the real nmbd with each limit one byte below nmbd's own figure.
# Usage: tools/router/memory.sh deps | size NMBD   (run from the repository root by
#        tools/router/build.sh, which exports the build target, the result folder NMB_GATE_OUT
#        and NMB_GATE_JOBS).   Exit: 0 as wanted, 1 not, 2 usage.
set -euo pipefail
export LC_ALL=C

readonly OUT=${NMB_GATE_OUT:?the result folder of tools/router/build.sh}
: "${NMB_GATE_JOBS:?}"
# Packages the router build must not link, for the memory they bring (whole import paths).
readonly MEMORY_DEPS='^(crypto/rand|crypto/internal/fips140/drbg)$'
# Budgets (bytes of MemSiz). What bounds them: the board has 24.9 MB for Linux and about 8 MB
# free when idle; with vm.overcommit_memory=0 the kernel refuses a mapping it cannot back, and
# the writable segment is memory that is never given back to the page cache.
#   writable  measured 2026-11-21, go1.27.4, linux/mips softfloat, -tags router: 204,080 B
#             (68,928 B of it in the file; the rest is the runtime's own zero-filled state; a
#             program that only prints a line has 169,908 B). Budget: that plus 10 %, rounded
#             up to 64 KiB, as router:size does it. It is 1 % of the board's RAM and 1/128 of
#             the array that caused the fault, so a table of some hundred KiB already fails.
#   load      no segment above the stripped file budget of router:size (4,784,128 B): a
#             read-only segment is file content, so above it something is zero-filled.
#   sum       the two together: every file byte mapped and the writable budget on top.
# Raise one only with a new measurement and its reason here.
readonly BUDGET_WRITABLE=262144
readonly BUDGET_LOAD=4784128
readonly BUDGET_SUM=5046272
readonly ARCH_OPKG=mips_24kc

d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT

fail() {
	echo "$*"
	exit 1
}

# plants: two programs outside the module, built for the router target like nmbd. fault calls
# crypto/rand for 16 bytes, which is all internal/statefile did; plain prints a line.
plants() {
	mkdir -p -- "$d/fault" "$d/plain"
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
	echo 'plants: the program calling crypto/rand is refused for both packages, the plain one passes'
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

# memsize FILE WRITABLE LOAD SUM: the rule on one program.
memsize() {
	"$OUT/bin/ipktool" memsize -in "$1" -max-writable "$2" -max-load "$3" -max-sum "$4"
}

# refused WHAT FILE WRITABLE LOAD SUM: the rule must refuse (exit 1, not a usage error).
refused() {
	local what=$1 rc=0
	shift
	memsize "$@" >"$d/refused.log" 2>&1 || rc=$?
	[ "$rc" -eq 1 ] || fail "the rule did not refuse $what (exit $rc): $(tr '\n' ' ' <"$d/refused.log")"
	grep -q 'over the budget' -- "$d/refused.log" || fail "the rule refused $what for another reason: $(tr '\n' ' ' <"$d/refused.log")"
}

step_size() {
	local bin=$1 lines writable largest sum
	mkdir -p -- "$OUT/bin"
	env -u GOOS -u GOARCH -u GOMIPS go build -o "$OUT/bin/ipktool" ./tools/router/ipktool
	plants
	go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$d/fault.bin" "$d/fault/main.go"
	go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$d/plain.bin" "$d/plain/main.go"
	refused 'the planted program calling crypto/rand' "$d/fault.bin" "$BUDGET_WRITABLE" "$BUDGET_LOAD" "$BUDGET_SUM"
	grep -q '(writable)' -- "$d/refused.log" || fail 'the planted program was not refused for its writable segment'
	memsize "$d/plain.bin" "$BUDGET_WRITABLE" "$BUDGET_LOAD" "$BUDGET_SUM" >/dev/null || fail 'the rule refuses a program that only prints a line'
	lines=$(memsize "$bin" "$BUDGET_WRITABLE" "$BUDGET_LOAD" "$BUDGET_SUM") || {
		printf '%s\n' "$lines"
		return 1
	}
	printf '%s\n' "$lines"
	writable=$(awk -F '\t' '$3 == "writable" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' <<<"$lines")
	largest=$(awk -F '\t' '$2 != "sum" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' <<<"$lines")
	sum=$(awk -F '\t' '$2 == "sum" { print $4 }' <<<"$lines")
	if [ "$writable" -le 0 ] || [ "$largest" -le 0 ] || [ "${sum:-0}" -le 0 ]; then
		fail "no figures read from the rule's output"
	fi
	refused 'nmbd with the writable limit one byte below its own' "$bin" "$((writable - 1))" "$BUDGET_LOAD" "$BUDGET_SUM"
	refused 'nmbd with the segment limit one byte below its own' "$bin" "$largest" "$((largest - 1))" "$BUDGET_SUM"
	refused 'nmbd with the sum limit one byte below its own' "$bin" "$BUDGET_WRITABLE" "$BUDGET_LOAD" "$((sum - 1))"
	echo 'plants: the program calling crypto/rand is refused for its writable segment, the plain one passes, nmbd is refused one byte below each of its figures'
	{
		printf 'router-%s\tload-writable\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$writable" "$BUDGET_WRITABLE"
		printf 'router-%s\tload-largest\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$largest" "$BUDGET_LOAD"
		printf 'router-%s\tload-sum\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$sum" "$BUDGET_SUM"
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
