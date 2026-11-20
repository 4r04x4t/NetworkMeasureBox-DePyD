#!/usr/bin/env bash
# Login test of an NMB image before it is flashed (brief RT-1043a3 9.5, K4; re-check finding 1):
# the router has no recovery way, so an image whose ssh key cannot log in is a dead router. The
# image's OWN dropbear binary is started from a copy of the root file system the build made
# (MIPS code through the PC's qemu-mips binfmt entry, chroot inside a user and network namespace
# of its own: the port is reachable by nothing outside this script), with the image's
# authorized_keys and /etc/config/dropbear, started as the image's init script starts it
# (-F, -s, -g, -b, -r with a host key made by the image's dropbearkey). The PC's OpenSSH client
# then talks to it. Nothing private is given to this script unless --identity is used.
#
# Usage: tools/router/key-login-test.sh --rootfs DIR --ipktool BIN [--identity FILE]
#   --rootfs    the built root file system (holds usr/sbin/dropbear, etc/dropbear/authorized_keys)
#   --ipktool   the ipktool binary (its "agent" command: an ssh agent WITHOUT a private key)
#   --identity  optional: the owner's PRIVATE key file. It is read by ssh alone (never by this
#               script, never copied, never printed); a passphrase is asked by ssh on the terminal
#
# What is PROVEN without --identity, each by the image's dropbear itself:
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
# Exit: 0 every step passed, 1 a step failed (do not flash), 2 usage or the PC lacks a tool.
set -euo pipefail
umask 077

readonly PORT=22022
readonly ADDR=127.0.0.1
readonly WAIT_STEPS=150
readonly SSH_LIMIT=120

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

# outer: checks the PC's tools, copies the root file system and starts the test in its namespaces.
outer() {
	local t self rc=0
	for t in unshare ip ssh ssh-keygen chroot; do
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
	work=$(mktemp -d "${TMPDIR:-/tmp}/nmb-login.XXXXXXXX")
	trap 'chmod -R u+w -- "$work" 2>/dev/null; rm -rf -- "$work"' EXIT
	cp -a -- "$rootfs" "$work/r"
	chmod -R u+w -- "$work/r"
	unshare -rn "$self" --rootfs "$work/r" --ipktool "$ipktool" --inner "$work" ${identity:+--identity "$identity"} || rc=$?
	return "$rc"
}

# option NAME: the value of one option of the image's /etc/config/dropbear (first section).
option() {
	sed -n "s/^[[:space:]]*option[[:space:]]\{1,\}$1[[:space:]]\{1,\}'\([^']*\)'[[:space:]]*\$/\1/p" r/etc/config/dropbear | head -n 1
}

# init_flags: the arguments the image's /etc/init.d/dropbear gives for these options; an image
# with password login on is not an NMB image.
init_flags() {
	local banner
	flags=(-F -E)
	case "$(option PasswordAuth)" in off | 0 | no | false) flags+=(-s) ;; *) die 'the image has PasswordAuth on' ;; esac
	case "$(option RootPasswordAuth)" in off | 0 | no | false) flags+=(-g) ;; *) die 'the image has RootPasswordAuth on' ;; esac
	banner=$(option BannerFile)
	[ -z "$banner" ] || flags+=(-b "$banner")
}

started=()
stop_all() {
	local p
	for p in "${started[@]}"; do kill -TERM "$p" 2>/dev/null || true; done
	for p in "${started[@]}"; do wait "$p" 2>/dev/null || true; done
}

# start_dropbear: host key by the image's dropbearkey (into /tmp, as the init script does), then the image's dropbear on the private
# loopback; waits until it listens.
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
		-o NumberOfPasswordPrompts=0 -o LogLevel=DEBUG1 "$@" -p "$PORT" "root@$ADDR" true >"$log.raw" 2>&1 </dev/null || crc=$?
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
		"${batch[@]}" -i "$identity" -p "$PORT" "root@$ADDR" true >identity.log 2>&1 || crc=$?
	if [ "$crc" -ne 0 ] || ! grep -qE "Pubkey auth succeeded for 'root' with [a-z0-9-]+ key $(printf '%s' "$fp" | sed 's/[+/]/\\&/g') from " server.log; then
		die 'the login with --identity FAILED: this private key does not open this image'
	fi
	printf '5. a real login as root with the private key of --identity succeeded\n'
}

inner_main() {
	cd -- "$inner"
	trap stop_all EXIT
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
