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
#   system:place  a test vehicle, not an install route (nmbd ships only inside the image, brief
#                 RT-1043a3 6.1): opkg install /tmp/nmb.ipk, judged by state and never by opkg's exit
#                 code: SHA-256 of /usr/sbin/nmbd and the init script equal --bin and --init, the
#                 passwd and group lines of nmb exact, one well-formed status stanza, root not full
#   system:procd  /etc/init.d/nmbd start, then exactly one process whose /proc/<pid>/exe is
#                 /usr/sbin/nmbd (never by name: ujail's parent carries the jail name), and the same
#                 PID again STABLE_S later (RT-1043c2: a single look right after start saw PIDs of a
#                 jail procd was respawning)
#   system:jail   that process and each of its threads: uid/gid 372, groups 372 only, every
#                 capability set 0 (none; SPD-1 round 2 removed CAP_NET_RAW), NoNewPrivs 1, Seccomp as JAIL_SECCOMP, the
#                 parent's exe /sbin/ujail
#   system:limits /proc/<pid>/limits: core 0, open files 64, file size 16384 (RT-1043b4), data 9437184 (RT-1043b3)
#   system:rss    VmRSS of that nmbd from /proc/<pid>/status; printed as 'nmbd rss: N kB'
#   system:respawn the process is killed seven times; each time a new PID appears within 40 s
#   system:user-clash with a foreign uid 372 in /etc/passwd the init script starts no process
#   system:fw     fw4 restart exits 0 and chain input of the loaded ruleset holds the rule line of
#                 the package's fw4 include exactly once, after the loopback accept and before the
#                 established accept and every zone jump (brief RT-1043b5)
#   system:clock  (DIAG-1; again as system:clock-again before rss, hour and status-hour) the guest's
#                 uptime after the boot is at most CLOCK_FACTOR times the PC's time
#                 since QEMU started plus CLOCK_SLACK_S: twice the guest's clock ran away under a
#                 loaded PC (kernel time of hours minutes after the boot, RCU stall reports), and
#                 every step after it judged nonsense; such a guest runs no further step
#   system:stop   the guest powers off by itself; on a timeout only this guest's PID is stopped
# A kernel panic or 'System halted' on the console ends the wait at once (RT-1043c2: at 32 MiB the
# initramfs does not fit, the kernel panics and QEMU stays up halted), and the guest is stopped.
# On INT, TERM or HUP (and on any exit) the runner stops its own guest PID (TERM, then KILL) and
# waits for it. The guest inherits the lock descriptor (fd 9), so the lock is held as long as the
# runner or its guest lives: a SIGKILLed runner cannot leave an orphan guest without the lock.
# The malta image is not in the firmware set yet (brief RT-1043 Q-6: the owner has not approved the
# download). This script never downloads anything: the image path is an input.
# --daemon-steps (with --ipk; RT-1043b3): after system:procd the steps of brief RT-1043b section 9
# (tools/router/qemu-daemon.sh on the PC, guest-steps.sh in the guest on a second raw IDE disk);
# system:procd then looks again after DAEMON_STABLE_S. --hour: system:hour instead of the others;
# --status-hour (RT-1043b6): system:status-hour instead of the others (give --timeout 3800 or more).
# Usage: tools/router/qemu-system.sh --image FILE --sha256 HEX [--ipk FILE --bin NMBD --init INITSCRIPT
#                                    [--daemon-steps [--hour | --status-hour]]] [--ram MIB] [--timeout S] [--work DIR]
# Environment: NMB_QEMU_SYSTEM (default qemu-system-mips; a fake in the self-test),
#              NMB_QEMU_LOCK (default ~/nmb-work/qemu.lock), NMB_QEMU_POLL (default 1 s),
#              NMB_QEMU_IPERF_PORT (M-04a; only with --daemon-steps): instead of no network the
#              guest gets one restricted user-mode NIC (pcnet, restrict=on: no route to the PC
#              or beyond) whose only way out is a forward of 10.0.2.100:PORT to the PC's
#              127.0.0.1:PORT (nc per connection), where the caller runs an iperf3 server for
#              system:speedtest. Unset: -nic none, as before. The forward is qemufwd (DIAG-1:
#              nc let the PC's server push some 14 MB in 3 s into a queue the guest drains at 4-5
#              Mbit/s), each connection capped at FWD_BPS; NMB_QEMU_FWD names a built qemufwd,
#              else it is built from tools/router/qemufwd into the work folder.
# Exit: 0 all steps passed, 1 a step failed, 2 usage error or the lock is held.
set -euo pipefail
# shellcheck source=tools/router/qemu-daemon.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-daemon.sh"

readonly RAM_DEFAULT=32
readonly RAM_MAX=512
readonly TIMEOUT_DEFAULT=300
readonly PROMPT='Please press Enter to activate this console'
# The guest computes the mark, so the echoed command line does not match it.
readonly DONE_MARK='NMB-QEMU-DONE-2'
readonly DEVICE_RAM=32
readonly SECTOR=512
readonly STABLE_S=6
# 10 s after start plus 50 s: the same PID 60 s after start (brief RT-1043b section 9)
readonly DAEMON_STABLE_S=50
readonly IPK_DISK=/dev/sda
readonly HALT_RE='Kernel panic|System halted'
# The program procd starts and the parent it must have (brief RT-1043a3 4.4).
readonly GUEST_EXE=/usr/sbin/nmbd
readonly GUEST_JAIL_EXE=/sbin/ujail
readonly GUEST_INIT=/etc/init.d/nmbd
# /proc/<pid>/status rows of a jailed nmbd; Seccomp 2: nmbd's own filter (RT-1043a3-2, RT-1043b), on
# every thread (it is installed with TSYNC).
readonly JAIL_ROWS=$'Uid:\t372\t372\t372\t372\nGid:\t372\t372\t372\t372
CapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000
CapBnd:\t0000000000000000\nCapAmb:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2'
# The kernel pads the Units column with spaces (seen on the malta guest, RT-1043b3).
readonly LIMIT_ROWS='^Max core file size +0 +0 +bytes *$
^Max open files +64 +64 +files *$
^Max file size +16384 +16384 +bytes *$
^Max data size +9437184 +9437184 +bytes *$'
readonly USER_LINES=$'nmb:x:372:372:nmb:/var/run/nmb:/bin/false\nnmb:x:372:nmb'
readonly RESPAWN_KILLS=7
readonly RESPAWN_WAIT=40
# the forward's cap per connection (DIAG-1): the speed test's two streams at 1 Mbit/s each stay
# below the 4-5 Mbit/s the guest drains, so its control connection is never queued behind them
readonly FWD_BPS=1000000
# system:clock (DIAG-1): the guest's clock may run ahead of the PC's by this factor and slack
readonly CLOCK_FACTOR=2
readonly CLOCK_SLACK_S=60

die() {
	printf 'qemu-system: %s\n' "$*" >&2
	exit 2
}

image='' sha='' ipk='' bin='' init='' dsteps=0 hour=0 shour=0 ram=$RAM_DEFAULT timeout_s=$TIMEOUT_DEFAULT work=''
while [ "$#" -gt 0 ]; do
	case "$1" in
	--image) image=${2:?}; shift 2 ;;
	--sha256) sha=${2:?}; shift 2 ;;
	--ipk) ipk=${2:?}; shift 2 ;;
	--bin) bin=${2:?}; shift 2 ;;
	--init) init=${2:?}; shift 2 ;;
	--ram) ram=${2:?}; shift 2 ;;
	--timeout) timeout_s=${2:?}; shift 2 ;;
	--work) work=${2:?}; shift 2 ;;
	--daemon-steps) dsteps=1; shift ;;
	--hour) hour=1; shift ;;
	--status-hour) shour=1; shift ;;
	*) die "usage: qemu-system.sh --image FILE --sha256 HEX [--ipk FILE] [--ram MIB] [--timeout S] [--work DIR]" ;;
	esac
done
[ -n "$image" ] || die "--image is needed (the malta/be image is not downloaded by this script, Q-6)"
[[ "$sha" =~ ^[0-9a-f]{64}$ ]] || die "--sha256 must be 64 lower-case hex digits"
{ [[ "$ram" =~ ^[1-9][0-9]*$ ]] && [ "$ram" -le "$RAM_MAX" ]; } || die "--ram must be 1 to $RAM_MAX MiB"
[[ "$timeout_s" =~ ^[1-9][0-9]*$ ]] || die "--timeout must be a positive number of seconds"
QEMU=${NMB_QEMU_SYSTEM:-qemu-system-mips}
LOCK=${NMB_QEMU_LOCK:-$HOME/nmb-work/qemu.lock}
# seconds between two looks at the console for a command's mark (the self-test makes it short)
POLL=${NMB_QEMU_POLL:-1}
[[ "$POLL" =~ ^(1|0\.[1-9])$ ]] || die "NMB_QEMU_POLL must be 1 or 0.1 to 0.9"
command -v -- "$QEMU" >/dev/null || die "$QEMU is needed"
[ -z "$ipk" ] || [ -f "$ipk" ] || die "--ipk $ipk is not a file"
[ "$dsteps" -eq 0 ] || [ -n "$ipk" ] || die "--daemon-steps needs --ipk"
[ "$hour" -eq 0 ] || [ "$dsteps" -eq 1 ] || die "--hour needs --daemon-steps"
[ "$shour" -eq 0 ] || [ "$dsteps" -eq 1 ] || die "--status-hour needs --daemon-steps"
[ "$hour" -eq 0 ] || [ "$shour" -eq 0 ] || die "--hour and --status-hour are two guest runs"
IPERF_PORT=${NMB_QEMU_IPERF_PORT:-}
[ -z "$IPERF_PORT" ] || { [[ "$IPERF_PORT" =~ ^[1-9][0-9]{0,4}$ ]] && [ "$IPERF_PORT" -le 65535 ]; } || die "NMB_QEMU_IPERF_PORT must be a port"
[ -z "$IPERF_PORT" ] || [ "$dsteps" -eq 1 ] || die "NMB_QEMU_IPERF_PORT needs --daemon-steps"
[ -z "$ipk" ] || { [ -f "$bin" ] && [ -f "$init" ]; } || die "--ipk needs --bin and --init (the files the guest must end up with)"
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
	local end=$(($(host_up) + timeout_s))
	while [ "$(host_up)" -lt "$end" ]; do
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
	local end=$(($(host_up) + timeout_s))
	while kill -0 "$1" 2>/dev/null; do
		if [ "$(host_up)" -ge "$end" ] || halted "$log"; then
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
	local name=$1 end=$(($(host_up) + timeout_s)) got
	# shellcheck disable=SC2016 # expanded by the guest shell
	printf '%s; echo NMB-RC-%s-$((0+$?))\n' "$2" "$name" >&8
	while [ "$(host_up)" -lt "$end" ]; do
		got=$(tr -d '\r' <"$log" | grep -oE "^NMB-RC-$name-[0-9]+\$" | sed -n '$p') || true
		[ -z "$got" ] || return "${got##*-}"
		kill -0 "$pid" 2>/dev/null || return 99
		! halted "$log" || return 99
		sleep "$POLL"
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

# guest_out NAME COMMAND: like guest, and sets 'out' to the console lines this command produced.
guest_out() {
	local start rc=0
	start=$(wc -l <"$log")
	guest "$1" "$2" || rc=$?
	out=$(tail -n "+$((start + 1))" -- "$log" | tr -d '\r')
	return "$rc"
}

# The guest lists every PID whose exe is GUEST_EXE as NMB-PID-<pid> (the marker is built by the
# guest, so the echoed command line never matches ^NMB-PID-[0-9]+$).
# shellcheck disable=SC2016 # expanded by the guest shell
readonly LIST_PIDS='for p in /proc/[0-9]*; do [ "$(readlink $p/exe)" = '"$GUEST_EXE"' ] && echo NMB-PID-${p#/proc/}; done'

# pids_in TEXT: the PIDs listed in TEXT, one per line.
pids_in() {
	grep -oE '^NMB-PID-[0-9]+$' <<<"$1" | cut -d- -f3 || true
}

# one_pid NAME COMMAND: runs COMMAND then LIST_PIDS; sets 'npid' when exactly one PID is listed.
one_pid() {
	local pids n
	guest_out "$1" "$2; $LIST_PIDS" || true
	pids=$(pids_in "$out")
	n=$(grep -c . <<<"$pids" || true)
	[ "$n" -eq 1 ] || { echo "$n processes with exe $GUEST_EXE: ${pids//$'\n'/ }"; return 1; }
	npid=$pids
	echo "nmbd pid $npid (by /proc/<pid>/exe)"
}

# place_state: the state opkg left, never its exit code (fault hunt: opkg exited 0 after damaging
# its status file).
place_state() {
	local want_bin want_init got stanza use bad=0
	want_bin=$(sha256sum -- "$bin" | cut -d' ' -f1)
	want_init=$(sha256sum -- "$init" | cut -d' ' -f1)
	guest_out place-opkg 'opkg install /tmp/nmb.ipk' || echo "opkg exit code $? (not used)"
	guest_out place-sha "sha256sum $GUEST_EXE $GUEST_INIT" || true
	got=$(grep -E "^[0-9a-f]{64}  $GUEST_EXE\$" <<<"$out" | cut -d' ' -f1 || true)
	[ "$got" = "$want_bin" ] || { echo "guest $GUEST_EXE sha256 '$got', expected $want_bin"; bad=1; }
	got=$(grep -E "^[0-9a-f]{64}  $GUEST_INIT\$" <<<"$out" | cut -d' ' -f1 || true)
	[ "$got" = "$want_init" ] || { echo "guest $GUEST_INIT sha256 '$got', expected $want_init"; bad=1; }
	guest_out place-user "grep -h '^nmb:' /etc/passwd /etc/group" || true
	got=$(grep -E '^nmb:' <<<"$out" | grep -v grep || true)
	[ "$got" = "$USER_LINES" ] || { printf 'guest nmb lines:\n%s\nexpected:\n%s\n' "$got" "$USER_LINES"; bad=1; }
	guest_out place-status "sed -n '/^Package: nmbd\$/,/^\$/p' /usr/lib/opkg/status" || true
	stanza=$(sed -n '/^Package: nmbd$/,/^$/p' <<<"$out")
	if [ "$(grep -c '^Package: nmbd$' <<<"$stanza")" -ne 1 ] || ! grep -q '^Version: ' <<<"$stanza" ||
		# opkg 22.03 writes 'user' for a package named on its command line (seen on the malta guest, RT-1043b3)
		! grep -qxE 'Status: install (ok|user) installed' <<<"$stanza"; then
		printf 'status stanza of nmbd not present once and well-formed:\n%s\n' "$stanza"
		bad=1
	fi
	guest_out place-df 'df /' || true
	use=$(grep -oE '[0-9]+% /$' <<<"$out" | sed -n '$s/% \/$//p')
	{ [ -n "$use" ] && [ "$use" -lt 100 ]; } || { echo "guest root use '${use:-none}%': full or unknown"; bad=1; }
	[ "$bad" -eq 0 ] && echo 'placed: test vehicle only, judged by state'
	return "$bad"
}

# jail_rows: every /proc/<pid>/status and task status of npid has JAIL_ROWS; the parent is ujail.
jail_rows() {
	local row n n_ok bad=0 ppexe
	# shellcheck disable=SC2016 # expanded by the guest shell
	guest_out jail "for f in /proc/$npid/status /proc/$npid/task/*/status; do echo NMB-FILE; cat \$f; done; readlink /proc/\$(awk '/^PPid:/ {print \$2}' /proc/$npid/status)/exe | sed 's/^/NMB-PPEXE /'" || true
	n=$(grep -c '^NMB-FILE$' <<<"$out" || true)
	[ "$n" -ge 2 ] || { echo "status files read: $n (process and at least one thread expected)"; return 1; }
	while IFS= read -r row; do
		[ "$(grep -cxF -- "$row" <<<"$out")" -eq "$n" ] || { echo "not on all $n status files: ${row//$'\t'/ }"; bad=1; }
	done <<<"$JAIL_ROWS"
	# Groups: only 372, once or more (procd's setgroups lists the group twice: '372 372 ' on the guest)
	n_ok=$(grep -cE $'^Groups:\t(372 ?)+$' <<<"$out" || true)
	[ "$n_ok" -eq "$n" ] || { echo "Groups other than 372 only on $((n - n_ok)) of $n status files"; bad=1; }
	ppexe=$(sed -n 's/^NMB-PPEXE //p' <<<"$out" | sed -n '$p')
	[ "$ppexe" = "$GUEST_JAIL_EXE" ] || { echo "parent exe '$ppexe', expected $GUEST_JAIL_EXE"; bad=1; }
	return "$bad"
}

limit_rows() {
	local row bad=0
	guest_out limits "cat /proc/$npid/limits" || true
	while IFS= read -r row; do
		grep -qE -- "$row" <<<"$out" || { echo "no limits row /$row/"; bad=1; }
	done <<<"$LIMIT_ROWS"
	return "$bad"
}

step_rss() {
	guest_out rss "grep '^VmRSS:' /proc/$npid/status" || return 1
	local kb
	kb=$(grep -oE '^VmRSS:[[:space:]]+[0-9]+ kB' <<<"$out" | sed -n '$p' | grep -oE '[0-9]+')
	[ -n "$kb" ] || { echo 'no VmRSS line'; return 1; }
	printf 'nmbd rss: %s kB\n' "$kb"
}

# respawn_kills: procd must start a new process after every one of RESPAWN_KILLS kills (one more
# than the old limit of respawn 3600 5 5).
respawn_kills() {
	local i old
	for i in $(seq "$RESPAWN_KILLS"); do
		old=$npid
		# shellcheck disable=SC2016 # expanded by the guest shell
		one_pid "respawn$i" "kill -9 $old; n=0; while [ \$n -lt $RESPAWN_WAIT ]; do sleep 1; n=\$((n+1)); [ \"\$(readlink /proc/$old/exe)\" ] || for p in /proc/[0-9]*; do [ \"\$(readlink \$p/exe)\" = $GUEST_EXE ] && n=$RESPAWN_WAIT; done; done" >/dev/null ||
			{ echo "kill $i: no single new process within $RESPAWN_WAIT s"; return 1; }
		[ "$npid" != "$old" ] || { echo "kill $i: pid $old still there"; return 1; }
		echo "kill $i: pid $old -> $npid"
	done
}

# user_clash: with a foreign uid 372 the init script must refuse; passwd is restored afterwards.
user_clash() {
	local pids rc=0
	guest_out clash "$GUEST_INIT stop; sleep 2; cp /etc/passwd /tmp/passwd.nmb; echo other:x:372:100::/:/bin/false >>/etc/passwd; $GUEST_INIT start; sleep 5; $LIST_PIDS; cp /tmp/passwd.nmb /etc/passwd" || true
	pids=$(pids_in "$out")
	[ -z "$pids" ] || { echo "the init script started nmbd with a foreign uid 372: ${pids//$'\n'/ }"; rc=1; }
	grep -q 'refusing to start' <<<"$out" || { echo 'no refusal message on the console'; rc=1; }
	[ "$rc" -eq 1 ] || echo 'foreign uid 372: refused, no process'
	return "$rc"
}

# host_up: the PC's own uptime in whole seconds (monotonic: bash's SECONDS follows the wall clock,
# which the PC's time sync set back by 11 s in one self-test run). Every wait of this runner
# (wait_for, stop_guest, guest) counts on it: under WSL2 the wall clock jumped 21 s ahead during one
# 'sleep 1' and back again, and a SECONDS deadline failed system:boot, system:ipk or system:fw of
# a guest that had answered at once (gate main+int/2, 20% of self-test runs on an idle PC).
host_up() {
	local up _
	read -r up _ </proc/uptime
	echo "${up%%.*}"
}

# guest_clock: the guest's uptime (whole seconds) against the PC's seconds since QEMU started.
guest_clock() {
	local up host
	host=$(($(host_up) - qemu_t0))
	# a mark of its own per call: the first call's mark on the console would end the second's wait
	clock_seq=$((clock_seq + 1))
	guest_out "clock$clock_seq" 'cat /proc/uptime' || true
	up=$(grep -oE '^[0-9]+\.[0-9]+ [0-9]+\.[0-9]+$' <<<"$out" | sed -n '$s/\..*//p')
	echo "guest uptime ${up:-none} s after $host s of the PC's time"
	[[ "$up" =~ ^[0-9]+$ ]] || { echo 'no uptime from the guest'; return 1; }
	[ "$up" -le $((CLOCK_FACTOR * host + CLOCK_SLACK_S)) ] ||
		{ echo "the guest's clock ran away (more than $CLOCK_FACTOR times the PC's plus $CLOCK_SLACK_S s): no step can be judged"; return 1; }
}

# run_step NAME FUNCTION: runs FUNCTION and records the result; returns its code.
run_step() {
	local rc=0
	"$2" || rc=1
	result "$1" "$rc"
	return "$rc"
}

package_steps() {
	local npid='' out='' stable=$STABLE_S
	[ "$dsteps" -eq 0 ] || stable=$DAEMON_STABLE_S
	run_step system:ipk send_ipk || return 0
	run_step system:place place_state || return 0
	start_one() {
		local first
		one_pid procd "$GUEST_INIT start; sleep 10" || return 1
		first=$npid
		one_pid procd-stable "sleep $stable" >/dev/null || { echo "second look after $stable s failed"; return 1; }
		[ "$npid" = "$first" ] || { echo "pid $first changed to $npid within $stable s (respawning)"; return 1; }
		echo "nmbd pid $npid stable for $stable s"
	}
	run_step system:procd start_one || return 0
	if [ "$dsteps" -eq 1 ]; then
		daemon_steps
		return 0
	fi
	run_step system:jail jail_rows || true
	run_step system:limits limit_rows || true
	run_step system:rss step_rss || true
	# restart, not reload: reload exits 1 when fw4 is not loaded yet (RT-1043c2, the malta guest);
	# fw_include is qemu-daemon.sh's
	run_step system:fw fw_include || true
	run_step system:respawn respawn_kills || true
	run_step system:user-clash user_clash || true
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
gs_size='' gs_file="$(dirname -- "${BASH_SOURCE[0]}")/guest-steps.sh"
if [ "$dsteps" -eq 1 ]; then
	gs_size=$(stat -c %s -- "$gs_file")
	cp -- "$gs_file" "$work/gs.img"
	truncate -s $(((gs_size + SECTOR - 1) / SECTOR * SECTOR)) -- "$work/gs.img"
	drive+=(-drive "file=$work/gs.img,format=raw,if=ide,index=1,media=disk,snapshot=on")
fi
nic=(-nic none)
if [ -n "$IPERF_PORT" ]; then
	fwd=${NMB_QEMU_FWD:-$work/qemufwd}
	[ -n "${NMB_QEMU_FWD:-}" ] || (cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && go build -o "$fwd" ./tools/router/qemufwd) ||
		die "qemufwd could not be built"
	{ [ -x "$fwd" ] && [[ "$fwd" =~ ^[A-Za-z0-9_./-]+$ ]]; } || die "the forward $fwd is not an executable with a plain path"
	nic=(-nic "user,model=pcnet,restrict=on,guestfwd=tcp:10.0.2.100:$IPERF_PORT-cmd:$fwd -connect 127.0.0.1:$IPERF_PORT -down-bps $FWD_BPS -up-bps $FWD_BPS")
fi
"$QEMU" -M malta -cpu 24Kc -m "$ram" -nographic -no-reboot "${nic[@]}" "${drive[@]}" \
	-kernel "$image" -append 'console=ttyS0' <"$fifo" >"$log" 2>&1 &
pid=$! qemu_t0=$(host_up) clock_seq=0
exec 8>"$fifo"
printf 'guest pid %s, %s MiB, log %s\n' "$pid" "$ram" "$log"

rc=0
wait_for "$PROMPT" "$log" "$pid" || rc=1
result system:boot "$rc"
if [ "$rc" -eq 0 ]; then
	printf '\n' >&8
	out=''
	if run_step system:clock guest_clock; then
		[ -z "$ipk" ] || package_steps
	fi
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
