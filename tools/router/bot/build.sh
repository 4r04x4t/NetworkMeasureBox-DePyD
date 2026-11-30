#!/usr/bin/env bash
# Router build of the Telegram bot nmb-bot (package RT-BOT-1, step a; brief docs/briefs/RT-BOT-1.md
# sections 4, 5.1 D1, 5.8): a program of its own beside nmbd, for the TP-Link TL-WR1043ND v1
# (OpenWrt 22.03.7, mips_24kc). It is not a step of tools/gate.sh yet (the orchestrator's file;
# proposed: one step router:bot that runs this script).
#   bot:deps   nmbd's router build links nothing of nmb/internal/bot, no crypto/tls, no crypto/x509
#              and no net/http (B-R01: the bot is a separate program); the bot links no net/http,
#              only nmb/internal/bot/tlsdial imports crypto/tls and crypto/x509, and its packages of
#              this module are the reviewed ones; none of them carries a go:linkname line
#   bot:build  nmb-bot for linux/mips GOMIPS=softfloat with GOFIPS140=certified, -tags router, CGO
#              off, -trimpath, -s -w; the binary must say GOFIPS140=v1.0.0 and fips140=off
#   bot:size   stripped and xz -9e size against the bot's own early-warning budget
#   bot:mem    (B-R02) no writable LOAD segment above 524,288 B: the rule is first shown the fault,
#              the same program built without GOFIPS140, whose writable segment is about 32 MiB
#              of zero-filled memory that the 32 MiB board cannot map
#   bot:run    nmb-bot --version and --help under qemu-mips-static; an argument that is no option
#              is a usage error that echoes nothing
#   bot:test   the bot's packages' tests under qemu-mips-static (not with --no-test)
# Usage: tools/router/bot/build.sh [--no-test]   (run from anywhere; NMB_GATE_JOBS as the gate)
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../../lib.sh"

# Budget (bytes), an early warning for this program alone. The brief (section 8) named
# 5,570,560 B stripped and 1,441,792 B xz from its probe (TLS with one pinned root: 5,111,999 B
# and 1,316,924 B) plus an estimate of 30 to 50 KB xz for the bot's own code. That estimate left
# out what the brief's own design links: the control-socket client (internal/ipc, internal/status,
# internal/statefile) and the settings reader (internal/config/speedconf) bring encoding/json and
# its reflection, 1,048,576 B stripped measured by a probe with the client alone.
# Measured 2026-11-30, go1.27.4, GOFIPS140=certified: 6,750,399 B stripped, 1,681,952 B xz -9e
# (docs/briefs/RT-BOT-1-notes.md has the table). Budget: that plus about 5 %, rounded up to
# 64 KiB. The brief's figures are passed by 1,179,839 B and 240,160 B: whether that is accepted,
# or the link to nmbd is rewritten without encoding/json, is the owner's decision (the notes'
# open question 1). The program is on the USB stick, so the figure that binds is the memory
# rule below, not the flash.
readonly BUDGET_STRIPPED=7143424
readonly BUDGET_XZ=1769472
# The memory rule of the bot (B-R02): the writable LOAD segment (the probe: 335,624 B); no
# segment above the stripped budget; and their sum.
readonly MAX_WRITABLE=524288
readonly MAX_LOAD=$BUDGET_STRIPPED
readonly MAX_SUM=$((BUDGET_STRIPPED + MAX_WRITABLE))
readonly ARCH_OPKG=mips_24kc
# What nmbd's router build must not link (whole import paths; nmb/internal/bot and below).
readonly NMBD_FORBIDDEN='^(nmb/internal/bot(/.*)?|nmb/cmd/nmb-bot|crypto/tls|crypto/x509|net/http(/.*)?)$'
# What the bot must not link.
readonly BOT_FORBIDDEN='^(net/http(/.*)?|os/exec|nmb/internal/routerd|nmb/internal/web(/.*)?|nmb/internal/probe(/.*)?|nmb/internal/speed(/.*)?|nmb/internal/bot/bottest)$'
# The bot's packages of this module (the same list as TestBotLinksTheReviewedPackages in
# cmd/nmb-bot): a new one is a new line here and needs a review.
readonly BOT_PACKAGES='nmb/cmd/nmb-bot
nmb/internal/bot
nmb/internal/bot/drop
nmb/internal/bot/msg
nmb/internal/bot/nmbdlink
nmb/internal/bot/queue
nmb/internal/bot/secret
nmb/internal/bot/tg
nmb/internal/bot/tlsdial
nmb/internal/bot/watch
nmb/internal/buildinfo
nmb/internal/clock
nmb/internal/config/schema
nmb/internal/config/speedconf
nmb/internal/ipc
nmb/internal/sandbox
nmb/internal/statefile
nmb/internal/statefile/kernrand
nmb/internal/statefile/strictjson
nmb/internal/status'
# The packages whose tests bot:test runs under qemu-mips-static.
readonly BOT_TESTS='./cmd/nmb-bot/... ./internal/bot/...'

tests=1
while [ "$#" -gt 0 ]; do
	case "$1" in
	--no-test) tests=0; shift ;;
	*) nmb_die "usage: tools/router/bot/build.sh [--no-test]" ;;
	esac
done
nmb_init
command -v qemu-mips-static >/dev/null || nmb_die "qemu-mips-static is needed"

export GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0
BIN="$NMB_ROOT/dist/router-$ARCH_OPKG/nmb-bot"
mkdir -p -- "${BIN%/*}"
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT

step_deps() {
	local nmbd bot bad own tls files linked
	nmbd=$(go list -deps -tags router ./cmd/nmbd)
	[ "$(wc -l <<<"$nmbd")" -gt 20 ] || { echo 'go list gave no package list of nmbd'; return 1; }
	bad=$(grep -E -- "$NMBD_FORBIDDEN" <<<"$nmbd" || true)
	if [ -n "$bad" ]; then
		printf 'the router build of nmbd links what belongs to the bot alone:\n%s\n' "$bad"
		return 1
	fi
	bot=$(go list -deps -tags router ./cmd/nmb-bot)
	# the rule must find its own subject: the bot does link the bot's packages and TLS
	for own in nmb/internal/bot/tlsdial crypto/tls crypto/x509; do
		grep -qxF -- "$own" <<<"$bot" || { echo "go list of nmb-bot lacks $own: the rule reads the wrong list"; return 1; }
	done
	bad=$(grep -E -- "$BOT_FORBIDDEN" <<<"$bot" || true)
	if [ -n "$bad" ]; then
		printf 'the bot links packages it must not:\n%s\n' "$bad"
		return 1
	fi
	own=$(grep -E '^nmb(/|$)' <<<"$bot" | sort)
	if [ "$own" != "$BOT_PACKAGES" ]; then
		printf 'the packages of this module in the bot are not the reviewed ones (< reviewed, > linked):\n'
		diff <(printf '%s\n' "$BOT_PACKAGES") <(printf '%s\n' "$own") || true
		return 1
	fi
	tls=$(go list -deps -tags router -f '{{if not .Standard}}{{.ImportPath}} {{join .Imports " "}}{{end}}' ./cmd/nmb-bot |
		awk '{ for (i = 2; i <= NF; i++) if ($i == "crypto/tls" || $i == "crypto/x509") print $1 }' | sort -u)
	if [ "$tls" != nmb/internal/bot/tlsdial ]; then
		printf 'crypto/tls or crypto/x509 is imported outside nmb/internal/bot/tlsdial:\n%s\n' "$tls"
		return 1
	fi
	# shellcheck disable=SC2016 # a Go template, not a shell expansion
	files=$(go list -deps -tags router -f '{{if not .Standard}}{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{end}}' ./cmd/nmb-bot | sed '/^$/d')
	linked=$(xargs -d '\n' grep -l 'go:linkname' <<<"$files" || true)
	if [ -n "$linked" ]; then
		printf 'files of the bot with a go:linkname line:\n%s\n' "$linked"
		return 1
	fi
	printf 'nmbd: %s packages, none of the bot, no TLS, no net/http\n' "$(wc -l <<<"$nmbd")"
	printf 'nmb-bot: %s packages, %s of this module (as reviewed), TLS only through nmb/internal/bot/tlsdial, no go:linkname in %s files\n' \
		"$(wc -l <<<"$bot")" "$(wc -l <<<"$own")" "$(wc -l <<<"$files")"
}

# build_bot OUT [ENV...]: the bot's build line, with extra environment settings.
build_bot() {
	local out=$1
	shift
	env "$@" go build -p "$NMB_GATE_JOBS" -tags router -trimpath -ldflags='-s -w' -o "$out" ./cmd/nmb-bot
}

step_build() {
	local info want syms
	build_bot "$BIN" GOFIPS140=certified
	info=$(go version -m "$BIN")
	printf '%s\n' "$info"
	# -tags: router and the tag the go tool adds for the frozen crypto module, and no other
	for want in CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat -trimpath=true -tags=router,fips140v1.0; do
		grep -qxF -- "	build	$want" <<<"$info" || {
			printf 'binary lacks the build setting %s (as the whole line)\n' "$want"
			return 1
		}
	done
	# the frozen crypto module, and not in FIPS mode (the //go:debug line of cmd/nmb-bot/main.go)
	grep -qE '^	build	GOFIPS140=v1\.0\.0' <<<"$info" || { echo 'binary was not built with the frozen crypto module (GOFIPS140=certified)'; return 1; }
	grep -qE '^	build	DefaultGODEBUG=.*fips140=off' <<<"$info" || { echo 'binary does not carry fips140=off'; return 1; }
	syms=$(go tool nm "$BIN" 2>&1 || true)
	grep -q 'no symbols' <<<"$syms" || {
		echo 'binary has a symbol table: -ldflags=-s -w was not applied'
		return 1
	}
}

step_size() {
	local stripped xzsize
	stripped=$(stat -c %s -- "$BIN")
	xzsize=$(xz -9e -T1 -c -- "$BIN" | wc -c)
	{
		printf 'router-%s-bot\tstripped\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$stripped" "$BUDGET_STRIPPED"
		printf 'router-%s-bot\txz-9e\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$xzsize" "$BUDGET_XZ"
	} >>"$NMB_OUT/router-bot-sizes.tsv"
	tail -n 2 -- "$NMB_OUT/router-bot-sizes.tsv"
	[ "$stripped" -le "$BUDGET_STRIPPED" ] || { echo "over the stripped budget"; return 1; }
	[ "$xzsize" -le "$BUDGET_XZ" ] || { echo "over the xz budget"; return 1; }
}

# memsize FILE: the bot's memory rule on one program.
memsize() {
	"$NMB_BIN/ipktool" memsize -in "$1" -max-writable "$MAX_WRITABLE" -max-load "$MAX_LOAD" -max-sum "$MAX_SUM"
}

step_mem() {
	local lines rc=0 writable sum
	env -u GOOS -u GOARCH -u GOMIPS go build -o "$NMB_BIN/ipktool" ./tools/router/ipktool
	# the fault first: the same program with the default crypto module
	build_bot "$d/nmb-bot-default" GOFIPS140=off
	memsize "$d/nmb-bot-default" >"$d/fault.log" 2>&1 || rc=$?
	if [ "$rc" -ne 1 ] || ! grep -q 'over the budget' -- "$d/fault.log" || ! grep -q '(writable)' -- "$d/fault.log"; then
		printf 'the rule did not refuse the bot built without GOFIPS140 for its writable segment (exit %s):\n' "$rc"
		cat -- "$d/fault.log"
		return 1
	fi
	printf 'plant: the bot built without GOFIPS140 is refused: %s\n' "$(grep '(writable)' -- "$d/fault.log" | head -n 1)"
	lines=$(memsize "$BIN") || {
		printf '%s\n' "$lines"
		return 1
	}
	printf '%s\n' "$lines"
	writable=$(awk -F '\t' '$1 == "load" && $3 == "writable" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' <<<"$lines")
	sum=$(awk -F '\t' '$1 == "load" && $2 == "sum" { print $4 }' <<<"$lines")
	if [ "$writable" -le 0 ] || [ "${sum:-0}" -le 0 ]; then
		echo "no figures read from the rule's output"
		return 1
	fi
	{
		printf 'router-%s-bot\tload-writable\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$writable" "$MAX_WRITABLE"
		printf 'router-%s-bot\tload-sum\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$sum" "$MAX_SUM"
	} >>"$NMB_OUT/router-bot-sizes.tsv"
	tail -n 2 -- "$NMB_OUT/router-bot-sizes.tsv"
}

step_run() {
	local out rc=0
	out=$(qemu-mips-static "$BIN" --version)
	printf '%s\n' "$out"
	grep -qx 'arch: mips' <<<"$out" || { echo '--version does not say arch: mips'; return 1; }
	out=$(qemu-mips-static "$BIN" --help)
	grep -q '^Usage: nmb-bot ' <<<"$out" || { echo '--help prints no usage'; return 1; }
	# an argument that is no option: exit 2, and no byte of it on either stream
	out=$(qemu-mips-static "$BIN" --token not-an-option-value 2>&1) || rc=$?
	if [ "$rc" -ne 2 ] || grep -q 'not-an-option-value' <<<"$out"; then
		printf 'a value on the command line: exit %s, output:\n%s\n' "$rc" "$out"
		return 1
	fi
	echo 'nmb-bot --version and --help run under qemu-mips-static; a value on the command line is a usage error and is not echoed'
}

step_test() {
	# shellcheck disable=SC2086 # two package patterns, split on purpose
	go test -p "$NMB_GATE_JOBS" -count=1 -tags router -exec qemu-mips-static $BOT_TESTS
}

: >"$NMB_OUT/router-bot-sizes.tsv"
nmb_run_step bot:deps "PC" step_deps
nmb_run_step bot:build "PC (cross build linux/mips softfloat, CGO_ENABLED=0, GOFIPS140=certified)" step_build
nmb_run_step bot:size "PC" step_size
nmb_run_step bot:mem "PC" step_mem
nmb_run_step bot:run "PC, qemu-mips-static user mode" step_run
if [ "$tests" -eq 1 ]; then
	nmb_run_step bot:test "PC, qemu-mips-static user mode" step_test
else
	printf 'bot:test not run (--no-test, local use only)\n'
fi
cat -- "$NMB_OUT/router-bot-sizes.tsv"
nmb_finish
