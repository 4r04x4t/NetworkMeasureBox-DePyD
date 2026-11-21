#!/usr/bin/env bash
# shellcheck disable=SC2015 # "check && pass || fail": pass is a printf and never fails
# Self-test of tools/router/key-login-test.sh (re-check finding 1) against the dropbear of the
# OpenWrt 22.03.7 root file system (the binary the NMB image holds: MIPS code through the PC's
# qemu-mips binfmt entry), with NMB's image-files laid over a copy of it and throw-away ssh keys
# made at test time. No real key, no network outside the test's own namespace.
# Cases: an ed25519 and an RSA 3072 key pass without a private key; a real login with the right
# private key passes, with another one it fails; an RSA key of 16384 bits (a blob built here, no
# such key is generated) is refused because the dropbear cannot load it, though it answers "this
# key may log in" for it; an authorized_keys others may write, an empty one, one that is no key,
# and an image with password login on are refused; a planted copy of the test without its
# "loaded the key" step lets the 16384-bit key through, so that step is what stops it.
# Third check (M1, m9, m10): an image whose /etc/config/dropbear would start no ssh server, or one
# root cannot use, is refused (enable '0', RootLogin '0', another Port, an Interface, a BannerFile
# that does not exist, a second section), and the planted copy with the old fixed arguments
# passes each of the first four; step 4 and the fingerprint compare of step 2 each have a case
# that a planted copy without that line fails; work folders that killed runs left are removed by
# marker and lock; a SIGTERM ends the inner part before the folder goes. The fakes of these cases
# are an ssh-keygen and an ssh in a folder put first in PATH; they pass everything on unless
# their variable is set.
# Fourth check (M1, M3): an image without a start link /etc/rc.d/S??dropbear to its init script is
# refused (missing, the stop link alone, a link to another file, a copy); the arguments the init
# script gives are read from the argv of the dropbear the test started; an argument the test does
# not know and RootPasswordAuth on are refused; a planted copy without each rule passes or is caught.
# Usage: tools/router/key-login-selftest.sh --rootfs DIR IPKTOOL
# Exit: 0 every case passed, 1 a case failed, 2 usage or environment.
set -euo pipefail

[ "$#" -eq 3 ] && [ "$1" = --rootfs ] && [ -x "$3" ] || { echo 'usage: key-login-selftest.sh --rootfs DIR IPKTOOL' >&2; exit 2; }
ROOTFS=$2
IPKTOOL=$(realpath -- "$3")
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS IPKTOOL HERE
[ -f "$ROOTFS/usr/sbin/dropbear" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }

T=$(mktemp -d)
trap 'chmod -R u+w -- "$T" 2>/dev/null; rm -rf -- "$T"' EXIT
readonly T
R="$T/r"
failed=0
pass() { printf 'PASS %s\n' "$1"; }
fail() {
	printf 'FAIL %s: %s\n' "$1" "$2"
	failed=1
}

# rsa_blob_line BITS: a "ssh-rsa BASE64" line with a made-up odd modulus of BITS bits (no key pair
# exists for it; generating a real 16384-bit key takes many minutes).
rsa_blob_line() {
	local bytes=$(($1 / 8))
	printf 'ssh-rsa '
	{
		printf '00000007'
		printf 'ssh-rsa' | xxd -p
		printf '00000003010001%08x00c1' "$((bytes + 1))"
		head -c "$((bytes - 2))" /dev/urandom | xxd -p
		printf '01'
	} | tr -d '\n' | xxd -r -p | base64 -w0
	printf '\n'
}

# stage FILE: FILE's key line (type and body) as the image's authorized_keys, 0600.
stage() {
	rm -f -- "$R/etc/dropbear/authorized_keys"
	cut -d' ' -f1,2 -- "$1" >"$R/etc/dropbear/authorized_keys"
	chmod 0600 -- "$R/etc/dropbear/authorized_keys"
}

# run [SCRIPT] -- ARGS...: the login test (or a planted copy), with the variables of renv;
# output in $T/out, rc in rc.
renv=()
run() {
	local script="$HERE/key-login-test.sh"
	[ "$1" = -- ] || { script=$1; shift; }
	shift
	rc=0
	env "${renv[@]}" TMPDIR="$T/tmp" PATH="$T/fakebin:$PATH" "$script" --rootfs "$R" --ipktool "$IPKTOOL" "$@" >"$T/out" 2>&1 || rc=$?
}

# planted NAME SEDEXPR: a copy of the login test with one rule changed; prints its path.
planted() {
	sed "$2" "$HERE/key-login-test.sh" >"$T/plant-$1.sh"
	chmod 0755 -- "$T/plant-$1.sh"
	! cmp -s "$T/plant-$1.sh" "$HERE/key-login-test.sh" && bash -n "$T/plant-$1.sh" || { echo "plant $1 changed nothing or does not parse" >&2; exit 2; }
	printf '%s\n' "$T/plant-$1.sh"
}

# passes NAME TEXT ARGS...: exit 0 with TEXT; refused NAME TEXT ARGS...: exit 1 with TEXT. Either
# way nothing is left in TMPDIR.
passes() {
	local name=$1 text=$2
	shift 2
	run -- "$@"
	[ "$rc" -eq 0 ] && grep -qF -- "$text" "$T/out" && [ -z "$(ls -A "$T/tmp")" ] && pass "$name" || fail "$name" "rc $rc: $(head -c 400 "$T/out")"
}
refused() {
	local name=$1 text=$2
	shift 2
	run -- "$@"
	[ "$rc" -eq 1 ] && grep -qF -- "$text" "$T/out" && ! grep -q 'key-login-test: passed' "$T/out" && [ -z "$(ls -A "$T/tmp")" ] &&
		pass "$name" || fail "$name" "rc $rc: $(head -c 400 "$T/out")"
}

mkdir -- "$T/tmp" "$T/k" "$T/fakebin"
# shellcheck source=tools/router/key-login-cases.sh
. "$HERE/key-login-cases.sh"
fakes
cp -a -- "$ROOTFS" "$R"
chmod -R u+w -- "$R"
cp -a -- "$HERE/image-files/." "$R/"
mkdir -p -- "$R/etc/dropbear"
chmod 0700 -- "$R/etc/dropbear"
ssh-keygen -q -t ed25519 -N '' -C 'someone@somehost' -f "$T/k/ed"
ssh-keygen -q -t ed25519 -N '' -C '' -f "$T/k/other"
ssh-keygen -q -t rsa -b 3072 -N '' -C '' -f "$T/k/rsa"
rsa_blob_line 16384 >"$T/k/rsa16384.pub"

stage "$T/k/ed.pub"
passes ed25519-accepted-and-loaded 'loaded the staged key with its own key reader'
grep -q '^1\. password login is off' "$T/out" && grep -q '^4\. a made-up key that is not staged is refused' "$T/out" &&
	grep -q '^NOT proven (no --identity)' "$T/out" && pass says-what-is-not-proven || fail says-what-is-not-proven "$(head -c 400 "$T/out")"
! grep -rqF -- "$(cut -d' ' -f2 <"$T/k/ed.pub")" "$T/out" && pass key-body-not-printed || fail key-body-not-printed 'the key body is in the output'
passes real-login-with-the-private-key '5. a real login as root' --identity "$T/k/ed"
refused login-with-another-private-key 'the login with --identity FAILED' --identity "$T/k/other"
stage "$T/k/rsa.pub"
passes rsa-3072-accepted-and-loaded 'loaded the staged key with its own key reader'
passes rsa-3072-real-login '5. a real login as root' --identity "$T/k/rsa"
# the lock-out of the re-check: the dropbear says "may log in" for this key and cannot load it
stage "$T/k/rsa16384.pub"
refused rsa-16384-not-loaded 'could NOT LOAD the staged key'
grep -q '^2\. the image dropbear accepts the staged key' "$T/out" && pass rsa-16384-passes-the-accept-step-only ||
	fail rsa-16384-passes-the-accept-step-only "$(head -c 400 "$T/out")"
# shellcheck disable=SC2016 # a line of the script, not expanded here
sed '/Pubkey auth bad signature for .root. with key \$fp from /,+1d' "$HERE/key-login-test.sh" >"$T/planted.sh"
chmod 0755 -- "$T/planted.sh"
run "$T/planted.sh" --
[ "$rc" -eq 0 ] && ! cmp -s "$T/planted.sh" "$HERE/key-login-test.sh" && pass plant-no-load-step-lets-rsa-16384-through ||
	fail plant-no-load-step-lets-rsa-16384-through "rc $rc: $(head -c 400 "$T/out")"
stage "$T/k/ed.pub"
chmod 0666 -- "$R/etc/dropbear/authorized_keys"
refused key-file-others-may-write 'does NOT accept the staged key'
: >"$R/etc/dropbear/authorized_keys"
chmod 0600 -- "$R/etc/dropbear/authorized_keys"
refused empty-key-file 'not exactly one line'
echo 'ssh-ed25519 AAAA' >"$R/etc/dropbear/authorized_keys"
refused no-key-in-key-file 'cannot read the staged key line'
stage "$T/k/ed.pub"
sed -i "s/option PasswordAuth 'off'/option PasswordAuth 'on'/" "$R/etc/config/dropbear"
refused password-login-on 'the image has PasswordAuth on'
cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
case_init_options
case_boot_link
case_init_rules
case_steps
case_work_folders
case_signals
if [ "$failed" -ne 0 ]; then
	echo 'key-login-selftest: FAILED'
	exit 1
fi
echo 'key-login-selftest: all cases passed'
