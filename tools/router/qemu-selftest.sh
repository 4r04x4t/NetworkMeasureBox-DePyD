#!/usr/bin/env bash
# Self-test of the RT-1043c QEMU runners against fakes (hermetic: no image, no QEMU, no network).
# Each case names the runner behaviour it protects; every case was seen failing once with a planted
# fault in the runner (docs/briefs/RT-1043c-notes.md, table "planted faults").
# Usage: tools/router/qemu-selftest.sh     Exit: 0 all cases passed, 1 a case failed.
set -euo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly HERE
readonly FAKES="$HERE/qemu-fakes"
USER_SH=${QEMU_USER_SH:-$HERE/qemu-user.sh}
SYSTEM_SH=${QEMU_SYSTEM_SH:-$HERE/qemu-system.sh}
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export NMB_QEMU_USER="$FAKES/qemu-user-fake" NMB_QEMU_SYSTEM="$FAKES/qemu-system-fake"
export NMB_QEMU_LOCK="$tmp/qemu.lock"

failed=0 cases=0
# expect NAME WANT_RC PATTERN COMMAND...: the command's exit code is WANT_RC and its output
# matches the extended regular expression PATTERN.
expect() {
	local name=$1 want=$2 pat=$3 rc=0 out
	shift 3
	cases=$((cases + 1))
	out=$("$@" 2>&1) || rc=$?
	if [ "$rc" -eq "$want" ] && grep -qE -- "$pat" <<<"$out"; then
		printf 'ok    %s\n' "$name"
	else
		failed=$((failed + 1))
		printf 'FAIL  %s: rc %s (want %s), /%s/ not found in:\n%s\n' "$name" "$rc" "$want" "$pat" "$out"
	fi
}

# A fake mips rootfs: the loader file and a busybox that does 'echo' and 'sh'.
root="$tmp/root"
mkdir -p -- "$root/lib" "$root/bin"
: >"$root/lib/ld-musl-mips-sf.so.1"
cat >"$root/bin/busybox" <<'EOF'
#!/bin/sh
cmd=$1; shift
case "$cmd" in echo) echo "$@" ;; sh) exec bash "$@" ;; *) exit 127 ;; esac
EOF
chmod +x "$root/bin/busybox"
mkbin() {
	printf '#!/bin/sh\n%s\n' "$2" >"$1"
	chmod +x "$1"
}
# shellcheck disable=SC2016 # the fakes' $1 is expanded by the fake, not here
# The fake nmbd answers --version and, like today's nmbd, refuses any other flag with exit 2.
mkbin "$tmp/nmbd" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) echo "nmbd: flag provided but not defined: $1" >&2; exit 2 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake
mkbin "$tmp/nmbd-daemon" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; --daemon) exit 0 ;; *) exit 2 ;; esac'
mkbin "$tmp/nmbd-le" 'printf "arch: mipsle\ngomips: softfloat\n"'
mkdir -p -- "$tmp/tests-ok" "$tmp/tests-bad"
mkbin "$tmp/tests-ok/nmb_internal_clock.test" 'exit 0'
mkbin "$tmp/tests-bad/nmb_internal_clock.test" 'echo "--- FAIL: TestX"; exit 1'
# The merged package file itself (no copy that could drift from it).
cp -- "$HERE/files/etc/init.d/nmbd" "$tmp/init"
# Planted fault of the init script: the run folder made as before RT-1043a2 (mkdir -p, chown
# that follows a symlink).
# shellcheck disable=SC2016 # sed text: $RUNDIR is expanded by the init script, not here
sed 's/^\trundir_ready || return 1$/\tmkdir -p "$RUNDIR"; chown nmb:nmb "$RUNDIR"; chmod 0750 "$RUNDIR"/' \
	"$tmp/init" >"$tmp/init-nosym"
sed 's/respawn 3600 5 5/respawn 0 0 0/' "$tmp/init" >"$tmp/init-bad"

expect user-rootfs-needs-loader 1 'has no lib/ld-musl-mips-sf.so.1' \
	"$USER_SH" --rootfs "$tmp" --bin "$tmp/nmbd" --work "$tmp/w1"
expect user-version-mips 0 'user:version	ok' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --work "$tmp/w2"
expect user-version-rejects-mipsle 1 'not arch: mips' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-le" --work "$tmp/w3"
expect user-tests-pass 0 'pass	nmb_internal_clock	rc 0' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-ok" --work "$tmp/w4"
expect user-tests-fail 1 'FAIL	nmb_internal_clock	rc 1' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-bad" --work "$tmp/w5"
expect user-init-matches 0 'user:init	ok' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6"
expect user-init-xfail-daemon 0 'not run/expected: --daemon waits for RT-1043b' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6x"
: >"$tmp/xfail-empty"
expect user-init-refused-flag-fails 1 'nmbd refuses the recorded arguments: --daemon' \
	env NMB_QEMU_XFAIL="$tmp/xfail-empty" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6e"
expect user-init-stale-xfail-fails 1 'still lists it' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-daemon" --init "$tmp/init" --work "$tmp/w6s"
expect user-init-symlink-refused 0 'planted symlink at the run folder refused' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6l"
expect user-init-symlink-followed-fails 1 'was not refused' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-nosym" --work "$tmp/w6n"
expect user-init-differs 1 'user:init	FAILED' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-bad" --work "$tmp/w7"

mkdir -p -- "$tmp/tests-mixed" "$tmp/tests-nr" "$tmp/src/internal"
cp -- "$tmp/tests-bad/nmb_internal_clock.test" "$tmp/tests-mixed/"
mkbin "$tmp/tests-mixed/nmb_internal_ring.test" 'exit 0'
cp -- "$tmp/tests-bad/nmb_internal_clock.test" "$tmp/tests-nr/"
printf 'nmb_internal_clock\tnetlink sockets are not emulated by qemu-user\n' >"$tmp/notrun"
expect user-notrun-skipped 0 'not-run	nmb_internal_clock	netlink sockets' \
	env NMB_QEMU_NOTRUN="$tmp/notrun" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-mixed" --work "$tmp/w8"
expect user-all-notrun-fails 1 'no test binary ran' \
	env NMB_QEMU_NOTRUN="$tmp/notrun" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-nr" --work "$tmp/w9"
expect user-src-missing-folder 1 'FAIL	nmb_internal_clock	no folder' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-ok" --src "$tmp/src" --work "$tmp/w10"
mkdir -p -- "$tmp/src/internal/clock"
expect user-src-folder 0 'pass	nmb_internal_clock	rc 0' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --tests "$tmp/tests-ok" --src "$tmp/src" --work "$tmp/w11"

img="$tmp/malta.elf"
printf 'fake malta image\n' >"$img"
good=$(sha256sum -- "$img" | cut -d' ' -f1)
bad=$(printf '%064d' 0)
expect system-sha-mismatch-refused 1 'system:image	FAILED' \
	"$SYSTEM_SH" --image "$img" --sha256 "$bad" --timeout 5 --work "$tmp/s1"
expect system-boot-free-stop 0 'Mem: +27216 ' \
	"$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 20 --work "$tmp/s2"
expect system-free-figures 0 'MemAvailable: +9800 kB' \
	"$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 20 --work "$tmp/s3"
FAKE_ARGS_OUT="$tmp/args" "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 20 --work "$tmp/s4" >/dev/null 2>&1 || true
expect system-ram-32-no-network 0 '^32$' grep -A1 -x -- '-m' "$tmp/args"
expect system-no-network 0 '^none$' grep -A1 -x -- '-nic' "$tmp/args"
expect system-ram-limit 2 'ram must be 1 to 512' \
	"$SYSTEM_SH" --image "$img" --sha256 "$good" --ram 600 --work "$tmp/s5"
expect system-hang-stopped-by-pid 1 'system:boot	FAILED' \
	timeout 30 env FAKE_MODE=hang "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 3 --work "$tmp/s6"
ipk="$tmp/nmbd.ipk"
head -c 3000 /dev/urandom >"$ipk"
expect system-ipk-opkg-procd-rss-fw 0 'nmbd rss: 4321 kB' \
	"$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s8"
expect system-fw-step 0 'system:fw	ok' \
	"$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s9"
expect system-opkg-failure-seen 1 'system:opkg	FAILED' \
	env FAKE_FAIL=opkg "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s10"
expect system-fw-failure-seen 1 'system:fw	FAILED' \
	env FAKE_FAIL=fw "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s11"
expect system-fw-include-missing-seen 1 'system:fw	FAILED' \
	env FAKE_FW_INCLUDE=missing "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s14"
expect system-procd-failure-seen 1 'system:procd	FAILED' \
	env FAKE_FAIL=procd "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s12"
expect system-ipk-corrupt-seen 1 'system:ipk	FAILED' \
	env FAKE_CORRUPT=1 "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s13"

# RT-1043c2 fixes (found by the first real guest run, docs/briefs/RT-1043c2-notes.md)
expect system-panic-ends-wait 1 'guest halted: Kernel panic' \
	timeout 30 env FAKE_MODE=panic "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 120 --work "$tmp/s15"
head -c 1000 /dev/urandom >"$tmp/odd.ipk"
FAKE_ARGS_OUT="$tmp/args2" "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$tmp/odd.ipk" --timeout 20 \
	--work "$tmp/s16" >"$tmp/s16.out" 2>&1 || true
expect system-ipk-by-disk 0 '^file=.*/ipk\.img,format=raw,if=ide,index=0,media=disk,snapshot=on$' \
	grep -A1 -x -- '-drive' "$tmp/args2"
expect system-ipk-disk-padded-size-kept 0 'system:ipk	ok' cat "$tmp/s16.out"
expect system-ipk-disk-sector-multiple 0 '^1024$' stat -c %s -- "$tmp/s16/ipk.img"

expect system-procd-respawn-seen 1 'system:procd	FAILED' \
	env FAKE_PROCD=respawn "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s17"
expect system-rss-several-pids 0 'nmbd rss: 4321 kB' \
	env FAKE_PIDS='1156 1179 1180' "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s18"

expect system-fw-not-loaded-at-boot 0 'system:fw	ok' \
	env FAKE_FW_LOADED=no "$SYSTEM_SH" --image "$img" --sha256 "$good" --ipk "$ipk" --timeout 20 --work "$tmp/s19"

# kill_case: the runner is SIGKILLed (no trap runs) while its guest hangs; the lock must stay held
# while that orphan guest lives, and be free once this test stops the guest by its PID.
kill_case() {
	local gp="$tmp/guest.kill" rpid gpid held=0
	cases=$((cases + 1))
	FAKE_MODE=hang FAKE_PID_OUT="$gp" "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 60 \
		--work "$tmp/sig-kill" >/dev/null 2>&1 &
	rpid=$!
	for _ in $(seq 50); do [ -s "$gp" ] && break; sleep 0.1; done
	gpid=$(cat -- "$gp" 2>/dev/null || true)
	kill -KILL "$rpid" 2>/dev/null || true
	wait "$rpid" 2>/dev/null || true
	# The runner's last 'sleep 1' child also inherited fd 9; after 3 s only the guest can hold it.
	sleep 3
	if [ -n "$gpid" ] && kill -0 "$gpid" 2>/dev/null && ! flock -n "$NMB_QEMU_LOCK" true; then held=1; fi
	[ -z "$gpid" ] || kill -KILL "$gpid" 2>/dev/null || true
	if [ -n "$gpid" ]; then
		for _ in $(seq 50); do kill -0 "$gpid" 2>/dev/null || break; sleep 0.1; done
	fi
	if [ "$held" -eq 1 ] && flock -w 5 "$NMB_QEMU_LOCK" true; then
		printf 'ok    system-kill-lock-held-by-guest\n'
	else
		failed=$((failed + 1))
		printf 'FAIL  system-kill-lock-held-by-guest: guest pid %s, held %s\n' "${gpid:-none}" "$held"
	fi
}
kill_case

# signal_case SIG (TERM or HUP; INT is ignored by a background job of a script, so it cannot be sent
# this way): the runner gets SIG while its guest hangs; the guest PID must be gone and the
# lock free afterwards.
signal_case() {
	local gp="$tmp/guest.$1" rpid gpid
	cases=$((cases + 1))
	FAKE_MODE=hang FAKE_PID_OUT="$gp" "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 60 \
		--work "$tmp/sig-$1" >/dev/null 2>&1 &
	rpid=$!
	for _ in $(seq 50); do [ -s "$gp" ] && break; sleep 0.1; done
	gpid=$(cat -- "$gp" 2>/dev/null || true)
	kill "-$1" "$rpid" 2>/dev/null || true
	# The runner has 15 s to stop its guest and end; after that the case fails.
	for _ in $(seq 150); do kill -0 "$rpid" 2>/dev/null || break; sleep 0.1; done
	if ! kill -0 "$rpid" 2>/dev/null && [ -n "$gpid" ] && ! kill -0 "$gpid" 2>/dev/null &&
		flock -n "$NMB_QEMU_LOCK" true; then
		wait "$rpid" 2>/dev/null || true
		printf 'ok    system-%s-stops-guest\n' "$1"
	else
		failed=$((failed + 1))
		printf 'FAIL  system-%s-stops-guest: guest pid %s alive or lock held\n' "$1" "${gpid:-none}"
		[ -z "$gpid" ] || kill -KILL "$gpid" 2>/dev/null || true
		kill -KILL "$rpid" 2>/dev/null || true
		wait "$rpid" 2>/dev/null || true
	fi
}
signal_case TERM

signal_case HUP

(
	exec 9>>"$NMB_QEMU_LOCK"
	flock 9
	expect system-one-guest-at-a-time 2 'holds' \
		"$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 5 --work "$tmp/s7"
	exit "$failed"
) || failed=$((failed + 1))
cases=$((cases + 1))

[ "$failed" -eq 0 ] || { printf 'qemu-selftest: %s failed\n' "$failed"; exit 1; }
printf 'qemu-selftest: %s cases passed\n' "$cases"
