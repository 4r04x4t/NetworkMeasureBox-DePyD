#!/usr/bin/env bash
# QEMU system guest of package RT-1043c: an OpenWrt malta/be (big-endian 24Kc, musl) guest with the
# RAM of the TL-WR1043ND v1 (32 MiB), one guest at a time under a lock, no network (hermetic).
#   system:image  the image is a file and its SHA-256 equals --sha256 (checked before it runs)
#   system:boot   the guest boots to the console prompt within --timeout seconds
#   system:free   'free' and /proc/meminfo in the guest; MemTotal and MemAvailable are printed
#   system:ipk    with --ipk: the package is attached as a raw IDE disk (a copy padded to 512-byte
#                 sectors, snapshot=on), read in the guest with head -c SIZE /dev/sda to /tmp/nmb.ipk,
#                 and its SHA-256 in the guest equals the one on the PC. (RT-1043c2: the console
#                 base64 route ran at about 195 B/s on the real guest, about 77 minutes for the package.)
#   system:opkg   opkg install /tmp/nmb.ipk exits 0
#   system:procd  /etc/init.d/nmbd start, then the same nmbd PIDs are there twice, STABLE_S apart
#                 (RT-1043c2: a single pidof right after start saw PIDs of a jail procd was respawning)
#   system:rss    VmRSS of each nmbd PID from /proc/<pid>/status; the largest is printed as
#                 'nmbd rss: N kB' (RT-1043c2: several PIDs made /proc/$(pidof nmbd) a bad path)
#   system:fw     fw4 restart exits 0 and the loaded ruleset names nmb (the package's firewall include)
#   system:stop   the guest powers off by itself; on a timeout only this guest's PID is stopped
# A kernel panic or 'System halted' on the console ends the wait at once (RT-1043c2: at 32 MiB the
# initramfs does not fit, the kernel panics and QEMU stays up halted), and the guest is stopped.
# On INT, TERM or HUP (and on any exit) the runner stops its own guest PID (TERM, then KILL) and
# waits for it. The guest inherits the lock descriptor (fd 9), so the lock is held as long as the
# runner or its guest lives: a SIGKILLed runner cannot leave an orphan guest without the lock.
# The malta image is not in the firmware set yet (brief RT-1043 Q-6: the owner has not approved the
# download). This script never downloads anything: the image path is an input.
# Usage: tools/router/qemu-system.sh --image FILE --sha256 HEX [--ipk FILE] [--ram MIB] [--timeout S] [--work DIR]
# Environment: NMB_QEMU_SYSTEM (default qemu-system-mips; a fake in the self-test),
#              NMB_QEMU_LOCK (default ~/nmb-work/qemu.lock).
# Exit: 0 all steps passed, 1 a step failed, 2 usage error or the lock is held.
set -euo pipefail

readonly RAM_DEFAULT=32
readonly RAM_MAX=512
readonly TIMEOUT_DEFAULT=300
readonly PROMPT='Please press Enter to activate this console'
# The guest computes the mark, so the echoed command line does not match it.
readonly DONE_MARK='NMB-QEMU-DONE-2'
readonly DEVICE_RAM=32
readonly SECTOR=512
readonly STABLE_S=6
readonly IPK_DISK=/dev/sda
readonly HALT_RE='Kernel panic|System halted'

die() {
	printf 'qemu-system: %s\n' "$*" >&2
	exit 2
}

image='' sha='' ipk='' ram=$RAM_DEFAULT timeout_s=$TIMEOUT_DEFAULT work=''
while [ "$#" -gt 0 ]; do
	case "$1" in
	--image) image=${2:?}; shift 2 ;;
	--sha256) sha=${2:?}; shift 2 ;;
	--ipk) ipk=${2:?}; shift 2 ;;
	--ram) ram=${2:?}; shift 2 ;;
	--timeout) timeout_s=${2:?}; shift 2 ;;
	--work) work=${2:?}; shift 2 ;;
	*) die "usage: qemu-system.sh --image FILE --sha256 HEX [--ipk FILE] [--ram MIB] [--timeout S] [--work DIR]" ;;
	esac
done
[ -n "$image" ] || die "--image is needed (the malta/be image is not downloaded by this script, Q-6)"
[[ "$sha" =~ ^[0-9a-f]{64}$ ]] || die "--sha256 must be 64 lower-case hex digits"
{ [[ "$ram" =~ ^[1-9][0-9]*$ ]] && [ "$ram" -le "$RAM_MAX" ]; } || die "--ram must be 1 to $RAM_MAX MiB"
[[ "$timeout_s" =~ ^[1-9][0-9]*$ ]] || die "--timeout must be a positive number of seconds"
QEMU=${NMB_QEMU_SYSTEM:-qemu-system-mips}
LOCK=${NMB_QEMU_LOCK:-$HOME/nmb-work/qemu.lock}
command -v -- "$QEMU" >/dev/null || die "$QEMU is needed"
[ -z "$ipk" ] || [ -f "$ipk" ] || die "--ipk $ipk is not a file"
[ "$ram" -le "$DEVICE_RAM" ] || printf 'qemu-system: warning: %s MiB is more than the device has (%s MiB)\n' "$ram" "$DEVICE_RAM" >&2
own_work=0
if [ -z "$work" ]; then
	work=$(mktemp -d)
	own_work=1
fi
mkdir -p -- "$work"
pid=''

# cleanup: stops this runner's guest PID only (TERM, then KILL), waits for it, then removes the
# work folder if the runner made it. Runs on exit and on INT, TERM, HUP.
cleanup() {
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		kill -TERM "$pid" 2>/dev/null || true
		for _ in 1 2 3 4 5; do
			kill -0 "$pid" 2>/dev/null || break
			sleep 1
		done
		kill -KILL "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	pid=''
	[ "$own_work" -eq 0 ] || rm -rf -- "$work"
}
trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM
trap 'cleanup; exit 129' HUP

exec 9>>"$LOCK" || die "cannot open the lock $LOCK"
flock -n 9 || die "another QEMU system guest holds $LOCK (one guest at a time)"

failed=0
result() {
	if [ "$2" -eq 0 ]; then
		printf '%s\tok\n' "$1"
	else
		failed=$((failed + 1))
		printf '%s\tFAILED\n' "$1"
	fi
}

check_image() {
	[ -f "$image" ] || { echo "no file $image"; return 1; }
	local got
	got=$(sha256sum -- "$image" | cut -d' ' -f1)
	[ "$got" = "$sha" ] || { echo "sha256 $got, expected $sha"; return 1; }
}

# halted LOG: 0 when the guest kernel panicked or halted (QEMU then stays up doing nothing).
halted() {
	grep -qE -- "$HALT_RE" "$1"
}

# wait_for TEXT LOG PID: 0 when TEXT appears in LOG, 1 when the guest ended, halted or the time ran out.
wait_for() {
	local end=$((SECONDS + timeout_s))
	while [ "$SECONDS" -lt "$end" ]; do
		grep -qF -- "$1" "$2" && return 0
		if halted "$2"; then
			echo "guest halted: $(grep -m1 -oE -- "($HALT_RE).*" "$2" | tr -d '\r')"
			return 1
		fi
		kill -0 "$3" 2>/dev/null || { grep -qF -- "$1" "$2"; return; }
		sleep 1
	done
	return 1
}

# stop_guest PID: waits for the guest to end; after the timeout stops this PID only (TERM, then KILL).
stop_guest() {
	local end=$((SECONDS + timeout_s))
	while kill -0 "$1" 2>/dev/null; do
		if [ "$SECONDS" -ge "$end" ] || halted "$log"; then
			kill -TERM "$1" 2>/dev/null || true
			sleep 2
			kill -KILL "$1" 2>/dev/null || true
			wait "$1" 2>/dev/null || true
			return 1
		fi
		sleep 1
	done
	wait "$1" 2>/dev/null || true
}

# guest NAME COMMAND: runs COMMAND in the guest; returns its exit code (99: no answer in time).
# The guest computes the mark from $?, so the echoed command line never matches it.
guest() {
	local name=$1 end=$((SECONDS + timeout_s)) got
	# shellcheck disable=SC2016 # expanded by the guest shell
	printf '%s; echo NMB-RC-%s-$((0+$?))\n' "$2" "$name" >&8
	while [ "$SECONDS" -lt "$end" ]; do
		got=$(tr -d '\r' <"$log" | grep -oE "^NMB-RC-$name-[0-9]+\$" | sed -n '$p') || true
		[ -z "$got" ] || return "${got##*-}"
		kill -0 "$pid" 2>/dev/null || return 99
		! halted "$log" || return 99
		sleep 1
	done
	return 99
}

# ipk_disk: a copy of the package padded to whole sectors (QEMU drops a partial last sector).
ipk_disk() {
	local size
	size=$(stat -c %s -- "$ipk")
	cp -- "$ipk" "$work/ipk.img"
	truncate -s $(((size + SECTOR - 1) / SECTOR * SECTOR)) -- "$work/ipk.img"
	ipk_size=$size
}

send_ipk() {
	local want got
	want=$(sha256sum -- "$ipk" | cut -d' ' -f1)
	guest ipk "head -c $ipk_size $IPK_DISK >/tmp/nmb.ipk && sha256sum /tmp/nmb.ipk" || return 1
	got=$(tr -d '\r' <"$log" | grep -oE '^[0-9a-f]{64}  /tmp/nmb.ipk' | sed -n '$p' | cut -d' ' -f1)
	[ "$got" = "$want" ] || { echo "guest sha256 '$got', expected $want"; return 1; }
}

step_rss() {
	# shellcheck disable=SC2016 # expanded by the guest shell
	guest rss 'for p in $(pidof nmbd); do grep "^VmRSS:" /proc/$p/status; done' || return 1
	local kb
	kb=$(tr -d '\r' <"$log" | grep -oE '^VmRSS:[[:space:]]+[0-9]+ kB' | grep -oE '[0-9]+' | sort -n | sed -n '$p')
	[ -n "$kb" ] || { echo 'no VmRSS line'; return 1; }
	printf 'nmbd rss: %s kB\n' "$kb"
}

package_steps() {
	local rc=0
	send_ipk || rc=1
	result system:ipk "$rc"
	[ "$rc" -eq 0 ] || return 0
	guest opkg 'opkg install /tmp/nmb.ipk' || rc=1
	result system:opkg "$rc"
	[ "$rc" -eq 0 ] || return 0
	# shellcheck disable=SC2016 # expanded by the guest shell
	guest procd "/etc/init.d/nmbd start && sleep 3 && a=\$(pidof nmbd) && sleep $STABLE_S && [ \"\$(pidof nmbd)\" = \"\$a\" ] && echo \"\$a\"" || rc=1
	result system:procd "$rc"
	[ "$rc" -eq 0 ] || return 0
	step_rss || rc=1
	result system:rss "$rc"
	rc=0
	# restart, not reload: reload exits 1 when fw4 is not loaded yet (RT-1043c2, the malta guest)
	guest fw 'fw4 restart && nft list ruleset | grep -q nmb' || rc=1
	result system:fw "$rc"
}

rc=0
check_image || rc=$?
result system:image "$rc"
[ "$rc" -eq 0 ] || exit 1

fifo="$work/console.in" log="$work/console.log"
rm -f -- "$fifo"
mkfifo -- "$fifo"
: >"$log"
drive=() ipk_size=''
if [ -n "$ipk" ]; then
	ipk_disk
	drive=(-drive "file=$work/ipk.img,format=raw,if=ide,index=0,media=disk,snapshot=on")
fi
"$QEMU" -M malta -cpu 24Kc -m "$ram" -nographic -no-reboot -nic none "${drive[@]}" \
	-kernel "$image" -append 'console=ttyS0' <"$fifo" >"$log" 2>&1 &
pid=$!
exec 8>"$fifo"
printf 'guest pid %s, %s MiB, log %s\n' "$pid" "$ram" "$log"

rc=0
wait_for "$PROMPT" "$log" "$pid" || rc=1
result system:boot "$rc"
if [ "$rc" -eq 0 ]; then
	printf '\n' >&8
	[ -z "$ipk" ] || package_steps
	# shellcheck disable=SC2016 # the guest shell expands $((1+1)), not this one
	printf '\nfree\ngrep -E "^(MemTotal|MemAvailable):" /proc/meminfo\necho NMB-QEMU-DONE-$((1+1))\npoweroff\n' >&8
	rc=0
	wait_for "$DONE_MARK" "$log" "$pid" || rc=1
	if [ "$rc" -eq 0 ]; then
		grep -E '^(Mem:|MemTotal:|MemAvailable:)' -- "$log" || rc=1
	fi
	result system:free "$rc"
fi
exec 8>&-
rc=0
stop_guest "$pid" || rc=1
pid=''
result system:stop "$rc"
[ "$failed" -eq 0 ] || { printf 'qemu-system: %s steps failed\n' "$failed"; exit 1; }
echo 'qemu-system: all steps passed'
