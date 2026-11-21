#!/usr/bin/env bash
# Login test of an NMB image before it is flashed (brief RT-1043a3 9.5, K4; re-check finding 1):
# the router has no recovery way, so an image whose ssh key cannot log in is a dead router. The
# image's OWN dropbear binary is started from a copy of the root file system the build made
# (MIPS code through the PC's qemu-mips binfmt entry, chroot inside a user and network namespace
# of its own: the port is reachable by nothing outside this script), with the image's
# authorized_keys, and with the arguments the image's OWN /etc/init.d/dropbear gives it for the
# image's /etc/config/dropbear: that script's dropbear_instance runs in the image's shell with
# the image's validate_data, procd's calls recorded (init_flags). Every argument it gives is
# either passed on or checked here; one this test does not know fails the test. The test's own:
# the port on the private loopback, the host key (made by the image's dropbearkey), -E.
# The PC's OpenSSH client then talks to it. Nothing private is given to this script unless
# --identity is used.
#
# Usage: tools/router/key-login-test.sh --rootfs DIR --ipktool BIN [--identity FILE]
#   --rootfs    the built root file system (holds usr/sbin/dropbear, etc/dropbear/authorized_keys)
#   --ipktool   the ipktool binary (its "agent" command: an ssh agent WITHOUT a private key)
#   --identity  optional: the owner's PRIVATE key file. It is read by ssh alone (never by this
#               script, never copied, never printed); a passphrase is asked by ssh on the terminal
#
# What is PROVEN without --identity, each by the image's dropbear itself:
#   0. (by the image's init script logic, not by its dropbear) exactly one dropbear would be
#      started at boot, on port 22 of every address, with root allowed (not enable '0', no Interface, no other Port, no RootLogin '0',
#      a BannerFile that exists), and the init script is enabled: the image root holds a start
#      link /etc/rc.d/S??dropbear that is a link to ../init.d/dropbear (boot_link; the stop link
#      K??dropbear starts nothing): otherwise the test fails before anything is asked
#   1. password login is off: the only method it offers for root is publickey
#   2. it finds /etc/dropbear/authorized_keys, accepts the file's owner and mode, and answers
#      "this key may log in" (SSH_MSG_USERAUTH_PK_OK) for exactly the staged key and root
#   3. given the staged key with a made-up signature, its own key reader LOADS the key and goes on
#      to the signature check ("bad signature" with the key's fingerprint in its log). A key it
#      cannot load (an RSA modulus that is too long for it) ends before that line and fails here
#   4. it answers no "may log in" for a made-up key that is not staged (the test can fail)
# What is NOT proven without --identity: that the owner holds the private half of the staged key
# and can use it (lost file, forgotten passphrase, a token that is not there), and that a true
# signature verifies. With --identity a real login as root is made (5.) and proves both.
# NEVER proven here: anything of the device itself (its kernel, flash, network ports, procd, the
# address it is reached at). The owner still proves the login on the device in stage 1 of the flash.
# The work folder ($TMPDIR/nmb-login.XXXXXXXX: the copy, logs, no private key) is locked on the
# folder itself for the whole run and carries a marker file; a signal ends the inner part first
# and removes the folder after it; a later run removes the folders killed runs left (own_work:
# exact name, a folder, this user, the marker, nobody holds the lock), as the recipe does with
# its staging folders.
# Exit: 0 every step passed, 1 a step failed (do not flash), 2 usage or the PC lacks a tool.
set -euo pipefail
umask 077

readonly PORT=22022
readonly ADDR=127.0.0.1
readonly WAIT_STEPS=150
readonly SSH_LIMIT=120
readonly SSH_PORT=22
readonly INNER_END_STEPS=50
readonly WORK_PATTERN=nmb-login
readonly WORK_NAME_RE='^nmb-login\.[A-Za-z0-9]{8}$'
readonly WORK_MARKER=.nmb-login-test-folder
readonly WORK_MARKER_TEXT='work folder of the NMB login test (tools/router/key-login-test.sh)'

die() {
	printf 'key-login-test: %s\n' "$1" >&2
	exit "${2:-1}"
}
usage() { die 'usage: key-login-test.sh --rootfs DIR --ipktool BIN [--identity FILE]' 2; }

parse_args() {
	rootfs='' ipktool='' identity='' inner=''
	while [ "$#" -gt 0 ]; do
		[ "$#" -ge 2 ] || usage
		case "$1" in
		--rootfs) rootfs=$2 ;;
		--ipktool) ipktool=$2 ;;
		--identity) identity=$2 ;;
		--inner) inner=$2 ;;
		*) usage ;;
		esac
		shift 2
	done
	if [ -z "$rootfs" ] || [ -z "$ipktool" ]; then usage; fi
	[ -x "$ipktool" ] || die "$ipktool is not an executable" 2
	[ -z "$identity" ] || [ -f "$identity" ] || die '--identity is not a file' 2
}

# own_work DIR: a work folder this test made, each rule on its own line.
own_work() {
	[[ "${1##*/}" =~ $WORK_NAME_RE ]] || return 1
	[ ! -L "$1" ] || return 1
	[ -d "$1" ] || return 1
	[ "$(stat -c %u -- "$1")" = "$(id -u)" ] || return 1
	[ -f "$1/$WORK_MARKER" ] && [ ! -L "$1/$WORK_MARKER" ] || return 1
	[ "$(cat -- "$1/$WORK_MARKER")" = "$WORK_MARKER_TEXT" ]
}

# remove_if_free DIR WAIT: removes a work folder of this test unless a live process holds its
# lock (the run and everything it started hold it) after WAIT seconds. Exit 0 removed, 1 held,
# 2 not ours.
remove_if_free() (
	own_work "$1" || exit 2
	exec 7<"$1" || exit 2
	flock -w "$2" 7 || exit 1
	[ "$1" -ef /proc/self/fd/7 ] || exit 2
	own_work "$1" || exit 2
	chmod -R u+w -- "$1" 2>/dev/null || true
	rm -rf -- "$1"
)

stale_work() {
	local d rc
	while IFS= read -r -d '' d; do
		rc=0
		remove_if_free "$d" 0 || rc=$?
		case "$rc" in
		0) printf 'removed a stale work folder of the login test: %s\n' "$d" ;;
		1) printf 'left a work folder that a running process holds: %s\n' "$d" ;;
		*) printf 'left alone, not a work folder this test made: %s\n' "$d" ;;
		esac
	done < <(find "${TMPDIR:-/tmp}" -maxdepth 1 -name "$WORK_PATTERN.*" -print0)
}

# end_inner: TERM to the inner part, which stops its dropbear, agent and client and ends.
end_inner() {
	local n=0
	[ -n "$ipid" ] || return 0
	kill -TERM "$ipid" 2>/dev/null || true
	while kill -0 "$ipid" 2>/dev/null && [ "$n" -lt "$INNER_END_STEPS" ]; do
		sleep 0.2
		n=$((n + 1))
	done
	kill -KILL "$ipid" 2>/dev/null || true
	wait "$ipid" 2>/dev/null || true
	ipid=''
}

# outer_cleanup: first the inner part, then the folder, and the folder only when nothing holds
# it any more (a process that outlived the inner part keeps it; a later run removes it).
outer_cleanup() {
	end_inner
	exec 8<&-
	remove_if_free "$work" 10 || printf 'key-login-test: left the work folder %s (a process still holds it)\n' "$work" >&2
}

# outer: checks the PC's tools, copies the root file system and starts the test in its namespaces.
outer() {
	local t self rc=0
	for t in unshare ip ssh ssh-keygen chroot flock; do
		command -v "$t" >/dev/null || die "$t is needed on the PC" 2
	done
	unshare -rn true 2>/dev/null || die 'unshare -rn (user and network namespace) is needed' 2
	if [ ! -f "$rootfs/usr/sbin/dropbear" ] || [ -L "$rootfs/usr/sbin/dropbear" ]; then
		die "$rootfs holds no dropbear"
	fi
	[ -f "$rootfs/etc/dropbear/authorized_keys" ] || die "$rootfs holds no /etc/dropbear/authorized_keys: nobody could log in"
	self=$(realpath -- "${BASH_SOURCE[0]}")
	ipktool=$(realpath -- "$ipktool")
	[ -z "$identity" ] || identity=$(realpath -- "$identity")
	stale_work
	ipid=''
	work=$(mktemp -d "${TMPDIR:-/tmp}/$WORK_PATTERN.XXXXXXXX")
	exec 8<"$work"
	flock -n 8 || die "cannot lock the work folder $work" 2
	trap outer_cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'exit 129' HUP
	printf '%s\n' "$WORK_MARKER_TEXT" >"$work/$WORK_MARKER"
	cp -a -- "$rootfs" "$work/r"
	chmod -R u+w -- "$work/r"
	# in the background, so that a signal is seen at once; the terminal stays its standard input
	unshare -rn "$self" --rootfs "$work/r" --ipktool "$ipktool" --inner "$work" ${identity:+--identity "$identity"} <&0 &
	ipid=$!
	wait "$ipid" || rc=$?
	ipid=''
	return "$rc"
}

# init_probe: the shell text that runs inside the image: its /etc/init.d/dropbear is sourced (it
# only defines functions), procd's calls print what they are given, and the script's own
# dropbear_instance runs for each section as its start_service runs it at boot (BOOT=1), through
# the image's validate_data. Prints "opt NAME VALUE" (the validated options), "instance",
# "arg ARGUMENT" per argument of the command, and what the script itself prints.
init_probe() {
	cat <<'EOF'
initscript=/etc/init.d/dropbear
. /lib/functions.sh
. /lib/functions/procd.sh
extra_command() { :; }
logger() { :; }
. /etc/init.d/dropbear
procd_open_instance() { echo instance; }
nmb_args() {
	[ "$1" = command ] || return 0
	shift
	for nmb_a in "$@"; do echo "arg $nmb_a"; done
}
procd_set_param() { nmb_args "$@"; }
procd_append_param() { nmb_args "$@"; }
procd_add_mdns() { :; }
procd_close_instance() { :; }
nmb_probe() {
	echo "section $1"
	echo "opt valid $2"
	echo "opt enable $enable"
	echo "opt Interface $Interface"
	echo "opt Port $Port"
	echo "opt RootLogin $RootLogin"
	dropbear_instance "$@"
}
BOOT=1
config_load dropbear
config_foreach validate_section_dropbear dropbear nmb_probe
echo probed
EOF
}

# probed NAME: the value the image's init script validated for option NAME.
probed() { sed -n "s/^opt $1 //p" init.out | head -n 1; }

# boot_link: the image's init script is run at boot only through a start link in /etc/rc.d (the
# image's rcS runs /etc/rc.d/S*; "enable" makes S19dropbear -> ../init.d/dropbear). At least one
# S??dropbear must be there, and each must be a link with exactly that text: a link to another
# file, or a copy, is not this init script.
boot_link() {
	local l found=0
	for l in r/etc/rc.d/S??dropbear; do
		[ -e "$l" ] || [ -L "$l" ] || continue
		if [ ! -L "$l" ] || [ "$(readlink -- "$l")" != ../init.d/dropbear ]; then
			die "the image's /etc/rc.d/${l##*/} is not a link to ../init.d/dropbear: its dropbear would not be started at boot"
		fi
		found=1
	done
	[ "$found" -eq 1 ] || die "the image has no start link /etc/rc.d/S??dropbear: its dropbear is not enabled at boot, no ssh server would start"
}

# init_flags: what the image's init script would start at boot, checked and turned into the
# arguments of the test's dropbear. Fails on anything that would leave the owner outside, and on
# any argument this test does not know.
init_flags() {
	local -a args
	local i a has_s=0 has_g=0
	boot_link
	mkdir -p -- r/tmp/lock
	init_probe >r/tmp/nmb-init-probe.sh
	chroot r /bin/sh /tmp/nmb-init-probe.sh >init.out 2>init.err || true
	grep -qx probed init.out || die "the image's init script logic did not run to its end: $(head -c 300 init.err)"
	[ "$(grep -c '^section ' init.out)" -eq 1 ] || die "the image's /etc/config/dropbear must hold exactly one dropbear section, found $(grep -c '^section ' init.out)"
	[ "$(probed valid)" = 0 ] || die "the image's init script refuses /etc/config/dropbear (a value is not valid, or the BannerFile does not exist): no ssh server would start"
	[ "$(probed enable)" != 0 ] || die "the image has enable '0': no ssh server would start"
	[ -z "$(probed Interface)" ] || die "the image has Interface '$(probed Interface)': ssh would wait for that interface and answer on its addresses alone; this test knows no Interface (the image sets none)"
	[ "$(probed Port)" = "$SSH_PORT" ] || die "the image has Port '$(probed Port)': ssh would not answer on port $SSH_PORT"
	[ "$(probed RootLogin)" != 0 ] || die "the image has RootLogin '0': its dropbear would refuse root, the only user"
	[ "$(grep -cx instance init.out)" -eq 1 ] || die "the image's init script starts no dropbear at boot"
	mapfile -t args < <(sed -n 's/^arg //p' init.out)
	[ "${args[0]:-}" = /usr/sbin/dropbear ] || die "the image's init script starts ${args[0]:-nothing}, not /usr/sbin/dropbear"
	flags=(-E)
	for ((i = 1; i < ${#args[@]}; i++)); do
		a=${args[$i]}
		case "$a" in
		-F | -a) flags+=("$a") ;;
		-s) has_s=1; flags+=(-s) ;;
		-g) has_g=1; flags+=(-g) ;;
		-w) die "the image's init script starts dropbear with -w: root could not log in" ;;
		-b | -I | -K | -T | -W) i=$((i + 1)); flags+=("$a" "${args[$i]:-}") ;;
		-P | -r) i=$((i + 1)) ;;
		-p)
			i=$((i + 1))
			[ "${args[$i]:-}" = "$SSH_PORT" ] || die "the image's init script binds dropbear to '${args[$i]:-}', not to port $SSH_PORT of every address"
			;;
		*) die "the image's init script gives dropbear the argument '$a', which this test does not know" ;;
		esac
	done
	[ "$has_s" -eq 1 ] || die 'the image has PasswordAuth on'
	[ "$has_g" -eq 1 ] || die 'the image has RootPasswordAuth on'
	printf "0. the image's init script starts one dropbear at boot: port %s, every address, root allowed\n" "$SSH_PORT"
}

started=()
cur=''
stop_all() {
	local p
	[ -z "$cur" ] || kill -TERM "$cur" 2>/dev/null || true
	for p in "${started[@]}"; do kill -TERM "$p" 2>/dev/null || true; done
	for p in "${started[@]}"; do wait "$p" 2>/dev/null || true; done
}

# start_dropbear: host key by the image's dropbearkey, then the image's dropbear with the init
# script's arguments on the private loopback; waits until it listens.
start_dropbear() {
	local n=0
	ip link set lo up || die 'cannot bring up the loopback of the namespace' 2
	mkdir -p -- r/tmp r/var/run r/dev r/root
	chroot r /usr/sbin/dropbear -V >/dev/null 2>&1 || die 'the image dropbear does not run here (qemu-mips binfmt entry missing?)' 2
	chroot r /usr/bin/dropbearkey -t ed25519 -f /tmp/hostkey >/dev/null 2>&1 || die 'the image dropbearkey failed'
	init_flags
	chroot r /usr/sbin/dropbear "${flags[@]}" -r /tmp/hostkey -P /tmp/dropbear.pid \
		-p "$ADDR:$PORT" >server.log 2>&1 &
	started+=("$!")
	until (exec 3<>"/dev/tcp/$ADDR/$PORT") 2>/dev/null; do
		n=$((n + 1))
		[ "$n" -lt "$WAIT_STEPS" ] || die "the image dropbear does not listen: $(head -c 300 server.log)"
		sleep 0.2
	done
}

start_agent() {
	local n=0
	"$ipktool" agent -sock ./agent.sock -key r/etc/dropbear/authorized_keys >agent.log 2>&1 &
	started+=("$!")
	until [ -S agent.sock ]; do
		n=$((n + 1))
		if [ "$n" -ge "$WAIT_STEPS" ] || ! kill -0 "${started[-1]}" 2>/dev/null; then
			die "the test agent did not start: $(head -c 300 agent.log)"
		fi
		sleep 0.2
	done
}

# client LOG ARGS...: one OpenSSH client run as root@ against the image's dropbear; reads no
# configuration, no known_hosts and no key but the ones named; rc in crc.
client() {
	local log=$1
	shift
	crc=0
	timeout "$SSH_LIMIT" ssh -v -F none -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o GlobalKnownHostsFile=/dev/null -o PreferredAuthentications=publickey -o PubkeyAuthentication=yes \
		-o NumberOfPasswordPrompts=0 -o LogLevel=DEBUG1 "$@" -p "$PORT" "root@$ADDR" true >"$log.raw" 2>&1 </dev/null &
	cur=$!
	wait "$cur" || crc=$?
	cur=''
	tr -d '\r' <"$log.raw" >"$log"
}

# staged_key: the image's key file must be one key line the PC's ssh-keygen can read; fp is its
# fingerprint (what the dropbear's log names).
staged_key() {
	cp -- r/etc/dropbear/authorized_keys staged.pub
	[ "$(wc -l <staged.pub)" -eq 1 ] || die 'the staged authorized_keys is not exactly one line'
	fp=$(ssh-keygen -l -f staged.pub 2>/dev/null | cut -d' ' -f2) || true
	[[ "$fp" =~ ^SHA256:[A-Za-z0-9+/]{43}$ ]] || die 'the PC ssh-keygen cannot read the staged key line'
}

# step_staged (1., 2., 3.): the staged key is offered with the key-less agent.
step_staged() {
	local accepted=1
	client staged.log -o BatchMode=yes -o IdentityAgent=./agent.sock -i staged.pub
	grep -qx 'debug1: Authentications that can continue: publickey' staged.log ||
		die 'the image dropbear offers something else than publickey for root (password login must be off)'
	printf '1. password login is off: the image dropbear offers only publickey for root\n'
	grep -qF "debug1: Server accepts key: staged.pub " staged.log || accepted=0
	grep -qF " $fp " staged.log || accepted=0
	[ "$accepted" -eq 1 ] ||
		die "the image dropbear does NOT accept the staged key $fp for root: this image would lock its owner out"
	printf '2. the image dropbear accepts the staged key for root (file found, owner and mode accepted): %s\n' "$fp"
	[ "$crc" -ne 0 ] || die 'a login without a private key succeeded: the test is broken'
	grep -qF "Pubkey auth bad signature for 'root' with key $fp from " server.log ||
		die "the image dropbear could NOT LOAD the staged key $fp (it never reached the signature check): this image would lock its owner out"
	printf '3. the image dropbear loaded the staged key with its own key reader and reached the signature check\n'
}

# step_control (4.): a key made here, not staged, must not be accepted.
step_control() {
	ssh-keygen -q -t ed25519 -N '' -C '' -f control
	client control.log -o BatchMode=yes -o IdentityAgent=none -i control.pub
	grep -qF 'debug1: Offering public key: control.pub ' control.log || die 'the control key was not offered: the test is broken'
	! grep -qF 'Server accepts key' control.log || die 'the image dropbear accepts a key that is not staged'
	printf '4. a made-up key that is not staged is refused\n'
}

# step_identity (5.): a real login with the owner's private key, read by ssh alone.
step_identity() {
	local -a batch=(-o BatchMode=yes)
	[ ! -t 0 ] || batch=()
	crc=0
	timeout "$SSH_LIMIT" ssh -F none -o IdentitiesOnly=yes -o IdentityAgent=none -o StrictHostKeyChecking=no \
		-o UserKnownHostsFile=/dev/null -o GlobalKnownHostsFile=/dev/null -o PreferredAuthentications=publickey \
		"${batch[@]}" -i "$identity" -p "$PORT" "root@$ADDR" true >identity.log 2>&1 <&0 &
	cur=$!
	wait "$cur" || crc=$?
	cur=''
	if [ "$crc" -ne 0 ] || ! grep -qE "Pubkey auth succeeded for 'root' with [a-z0-9-]+ key $(printf '%s' "$fp" | sed 's/[+/]/\\&/g') from " server.log; then
		die 'the login with --identity FAILED: this private key does not open this image'
	fi
	printf '5. a real login as root with the private key of --identity succeeded\n'
}

inner_main() {
	cd -- "$inner"
	trap stop_all EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'exit 129' HUP
	staged_key
	start_dropbear
	start_agent
	step_staged
	step_control
	if [ -n "$identity" ]; then
		step_identity
		printf 'key-login-test: passed, with a real login\n'
	else
		printf 'NOT proven (no --identity): that the owner holds and can use the private half of this key\n'
		printf 'key-login-test: passed (the image dropbear accepts and loads the staged key)\n'
	fi
}

parse_args "$@"
if [ -n "$inner" ]; then
	inner_main
else
	outer
fi
