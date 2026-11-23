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

# A fake mips rootfs: the loader file and a busybox that does 'echo' and 'sh', and the applets
# the init step needs (ls, awk, ln), linked as a rootfs links them. Each applet call is noted in
# $tmp/applets.log, so that a case can show that the init step used them and not the PC's tools.
root="$tmp/root"
mkdir -p -- "$root/lib" "$root/bin" "$root/usr/bin"
: >"$root/lib/ld-musl-mips-sf.so.1"
cat >"$root/bin/busybox" <<EOF
#!/bin/sh
cmd=\$1; shift
case "\$cmd" in
echo) echo "\$@" ;;
sh) exec bash "\$@" ;;
ls | awk | ln) echo "\$cmd" >>"$tmp/applets.log"; exec "\$cmd" "\$@" ;;
*) exit 127 ;;
esac
EOF
chmod +x "$root/bin/busybox"
ln -s busybox "$root/bin/ls"
ln -s busybox "$root/bin/ln"
ln -s ../../bin/busybox "$root/usr/bin/awk"
# The same rootfs without the awk applet.
cp -a -- "$root" "$tmp/root-noawk"
rm -- "$tmp/root-noawk/usr/bin/awk"
mkbin() {
	printf '#!/bin/sh\n%s\n' "$2" >"$1"
	chmod +x "$1"
}
# shellcheck disable=SC2016 # the fakes' $1 is expanded by the fake, not here
# The fake nmbd answers --version, refuses --daemon and --status as the real one does under QEMU
# user mode (no seccomp filter: the exact line, exit 1; RT-1043b1, RT-1043b2) and any other flag
# with exit 2.
readonly REFUSAL='nmbd: sandbox unsupported: seccomp filter not installed; refusing to start'
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
mkbin "$tmp/nmbd" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; --daemon | --status) echo "'"$REFUSAL"'" >&2; exit 1 ;; *) echo "nmbd: flag provided but not defined: $1" >&2; exit 2 ;; esac'
# Fakes of what RT-1043b2's rule must catch (B-R25): an nmbd whose status client runs under QEMU
# user mode (it finds no daemon and says so), and one that refuses --status but not with --json.
# shellcheck disable=SC2016 # expanded by the fake
mkbin "$tmp/nmbd-status-runs" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; --daemon) echo "'"$REFUSAL"'" >&2; exit 1 ;; --status) printf "daemon: unknown\nreason: no_answer\n"; exit 1 ;; *) exit 2 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake
mkbin "$tmp/nmbd-status-json-runs" 'case "$*" in --version) printf "arch: mips\ngomips: softfloat\n" ;; --daemon | --status) echo "'"$REFUSAL"'" >&2; exit 1 ;; "--status --json") echo "{\"known\":false,\"reason\":\"no_answer\"}"; exit 1 ;; *) exit 2 ;; esac'
# Fakes of what RT-1043b1's refusal rule must catch: the nmbd from before RT-1043b (usage error),
# one that refuses with the right code and another line, with an extra line, with the line and
# another code, and one whose daemon starts (it stays up until the runner's timeout).
# shellcheck disable=SC2016 # expanded by the fake
mkbin "$tmp/nmbd-old" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) echo "nmbd: flag provided but not defined: $1" >&2; exit 2 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
mkbin "$tmp/nmbd-otherline" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) echo "nmbd: cannot start" >&2; exit 1 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
mkbin "$tmp/nmbd-twolines" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) echo "{\"event\":\"component_start\"}"; echo "'"$REFUSAL"'" >&2; exit 1 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
mkbin "$tmp/nmbd-othercode" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) echo "'"$REFUSAL"'" >&2; exit 2 ;; esac'
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
mkbin "$tmp/nmbd-starts" 'case "$1" in --version) printf "arch: mips\ngomips: softfloat\n" ;; *) exec sleep 30 ;; esac'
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
# shellcheck disable=SC2016 # sed text: $RUNROOT is expanded by the init script, not here
sed 's/^\trundir_ready || return 1$/\tmkdir -p "$RUNROOT"; chown nmb:nmb "$RUNROOT"; chmod 0750 "$RUNROOT"/' \
	"$tmp/init" >"$tmp/init-nosym"
sed 's/respawn 3600 30 0/respawn 3600 5 5/' "$tmp/init" >"$tmp/init-bad"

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
# B-R33 (RT-1043b3): the data limit removed from the init script is seen by the want-file
sed 's/ data="9437184 9437184"//' "$tmp/init" >"$tmp/init-nodata"
expect user-init-data-removed-seen 1 'user:init	FAILED' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-nodata" --work "$tmp/w6d"
# The xfail mechanism of RT-1043a2 (kept for later arguments): with no refuse entry, a listed
# argument that nmbd refuses as a usage error is "not run/expected", an unlisted one fails, and
# a listed one that nmbd accepts is stale.
: >"$tmp/refuse-empty"
: >"$tmp/xfail-empty"
printf -- '--daemon\twaits for a later package\n' >"$tmp/xfail-daemon"
expect user-init-xfail-daemon 0 'not run/expected: --daemon waits for a later package' \
	env NMB_QEMU_REFUSE="$tmp/refuse-empty" NMB_QEMU_XFAIL="$tmp/xfail-daemon" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-old" --init "$tmp/init" --work "$tmp/w6x"
expect user-init-refused-flag-fails 1 'nmbd refuses the recorded arguments: --daemon' \
	env NMB_QEMU_REFUSE="$tmp/refuse-empty" NMB_QEMU_XFAIL="$tmp/xfail-empty" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-old" --init "$tmp/init" --work "$tmp/w6e"
expect user-init-stale-xfail-fails 1 'still lists it' \
	env NMB_QEMU_REFUSE="$tmp/refuse-empty" NMB_QEMU_XFAIL="$tmp/xfail-daemon" "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-daemon" --init "$tmp/init" --work "$tmp/w6s"
# RT-1043b1 B-R17 (verifier finding M4 on the real file): --daemon must be refused under QEMU
# user mode with exactly the listed exit code and line. The packaged lists are used here.
expect user-init-daemon-refused 0 'nmbd --daemon refused as listed \(exit code 1\): nmbd: sandbox unsupported: seccomp filter not installed; refusing to start' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6r"
# RT-1043b2 B-R25: the other rows of the packaged list, nmbd --status with and without --json.
expect user-init-status-refused 0 'nmbd --status refused as listed \(exit code 1\): nmbd: sandbox unsupported: seccomp filter not installed; refusing to start' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6t"
expect user-init-status-json-refused 0 'nmbd --status --json refused as listed \(exit code 1\)' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6t1"
expect user-init-status-runs-fails 1 'nmbd --status must refuse under QEMU user mode' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-status-runs" --init "$tmp/init" --work "$tmp/w6t2"
expect user-init-status-json-runs-fails 1 'nmbd --status --json must refuse under QEMU user mode' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-status-json-runs" --init "$tmp/init" --work "$tmp/w6t3"
expect user-init-daemon-starts-fails 1 'must refuse under QEMU user mode.*' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-starts" --init "$tmp/init" --work "$tmp/w6r1"
expect user-init-daemon-exit0-fails 1 'but gave exit code 0' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-daemon" --init "$tmp/init" --work "$tmp/w6r2"
expect user-init-daemon-other-line-fails 1 'but gave exit code 1 and:' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-otherline" --init "$tmp/init" --work "$tmp/w6r3"
expect user-init-daemon-extra-line-fails 1 'but gave exit code 1 and:' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-twolines" --init "$tmp/init" --work "$tmp/w6r4"
expect user-init-daemon-other-code-fails 1 'but gave exit code 2 and:' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-othercode" --init "$tmp/init" --work "$tmp/w6r5"
expect user-init-daemon-usage-error-fails 1 'but gave exit code 2 and:' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd-old" --init "$tmp/init" --work "$tmp/w6r6"
# RT-1043b1 B-R18: the two-level run folder. The fixtures at both levels are refused by the
# packaged script; each planted fault of the script is caught.
expect user-init-levels 0 "run folder fixture 'rootfile' refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6v"
expect user-init-levels-accepts-root 0 "run folder fixture 'ok' accepted: only the daemon's folder is made" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6v0"
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
sed 's/^\t\tmkdir -m 0700 "\$1" || return 1$/\t\tmkdir -p -m 0700 "$1" || return 1/' "$tmp/init" >"$tmp/init-mkdirp"
expect user-init-mkdir-p-fails 1 '^\+mkdir -p -m 0700 /tmp/nmb/nmbd' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-mkdirp" --work "$tmp/w6v1"
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
sed 's/^\t\tchown -h "\$2:\$2" "\$1" || return 1$/\t\tchown -R "$2:$2" "$1" || return 1/' "$tmp/init" >"$tmp/init-chownr"
expect user-init-chown-R-fails 1 '^\+chown -R nmb:nmb /tmp/nmb/nmbd' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-chownr" --work "$tmp/w6v2"
# shellcheck disable=SC2016 # sed text: expanded by the init script, not here
sed 's/^\tfolder_ready "\$RUNROOT\/\$RUNNAME" "\$RUNUSER" 0750$/\tmkdir -m 0700 "$RUNROOT\/$RUNNAME"; chown -h "$RUNUSER:$RUNUSER" "$RUNROOT\/$RUNNAME"; chmod 0750 "$RUNROOT\/$RUNNAME"/' \
	"$tmp/init" >"$tmp/init-sublevel"
expect user-init-sublevel-unchecked-fails 1 "run folder fixture 'sublink' was not refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-sublevel" --work "$tmp/w6v3"
# shellcheck disable=SC2016 # expanded by the fake or by the init script, not here
sed 's/^\tfolder_ready "\$RUNROOT" "\$ROOTUSER" 0755 || return 1$/\tfolder_ready "$RUNROOT" "$RUNUSER" 0750 || return 1/' "$tmp/init" >"$tmp/init-onelevel"
expect user-init-root-owned-by-nmb-fails 1 '^-chown -h root:root /tmp/nmb' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-onelevel" --work "$tmp/w6v4"
sed 's/^\tids_ok || return 1$/\tids_ok || return 1\n\tsleep 1/' "$tmp/init" >"$tmp/init-sleep"
expect user-init-sleep-fails 1 'the init script loops, waits or calls the network' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-sleep" --work "$tmp/w6v5"
sed 's/^\tids_ok || return 1$/\tfor _ in 1 2; do ids_ok || return 1; done/' "$tmp/init" >"$tmp/init-loop"
expect user-init-loop-fails 1 'the init script loops, waits or calls the network' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-loop" --work "$tmp/w6v6"
# RT-1043b1 fix round (verifier finding 11). The shim has no "set -e", as rc.common has none: a
# refusal that start_service does not act on opens the instance, and the cases see it.
sed 's/^\trundir_ready || return 1$/\trundir_ready/' "$tmp/init" >"$tmp/init-norc"
expect user-init-rundir-refusal-ignored-fails 1 "run folder fixture 'rootfile' was not refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-norc" --work "$tmp/w6g1"
sed 's/^\tids_ok || return 1$/\tids_ok/' "$tmp/init" >"$tmp/init-noidrc"
expect user-init-ids-refusal-ignored-fails 1 "id fixture 'uid' not refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-noidrc" --work "$tmp/w6g2"
# shellcheck disable=SC2016 # sed text: expanded by the init script, not here
sed 's/^\tfolder_ready "\$RUNROOT" "\$ROOTUSER" 0755 || return 1$/\tfolder_ready "$RUNROOT" "$ROOTUSER" 0755/' "$tmp/init" >"$tmp/init-norc2"
expect user-init-root-refusal-ignored-fails 1 "run folder fixture 'rootfile' was not refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-norc2" --work "$tmp/w6g3"
# A link of the expected owner to a real folder: only the symlink checks refuse it. Without the
# first check it is refused without its message (by the second); without both it is accepted.
expect user-init-rootlink-refused 0 "run folder fixture 'rootlink' refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6g4"
# shellcheck disable=SC2016 # sed text: expanded by the init script, not here
sed '/^\tif \[ -L "\$1" \]; then$/,/^\tfi$/d' "$tmp/init" >"$tmp/init-nofirstl"
if grep -q 'is a symlink' "$tmp/init-nofirstl"; then
	echo 'the first symlink check was not removed from the planted script'
	exit 1
fi
expect user-init-first-symlink-check-removed-fails 1 "run folder fixture 'rootlink' was not refused with \"/tmp/nmb is a symlink" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-nofirstl" --work "$tmp/w6g5"
# The check after mkdir: the shim's mkdir leaves a symlink at the path.
expect user-init-recheck-refused 0 'symlink that appeared after mkdir refused: no chmod, no instance' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6g6"
# shellcheck disable=SC2016 # sed text: expanded by the init script, not here
sed '/^\t\[ ! -L "\$1" \] || return 1$/d' "$tmp/init" >"$tmp/init-norecheck"
if cmp -s -- "$tmp/init" "$tmp/init-norecheck"; then
	echo 'the second symlink check was not removed from the planted script'
	exit 1
fi
expect user-init-recheck-removed-fails 1 'a symlink that appeared after mkdir was not refused' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-norecheck" --work "$tmp/w6g7"
# shellcheck disable=SC2016 # sed text: expanded by the init script, not here
sed 's/^\tfolder_ready "\$RUNROOT" "\$ROOTUSER" 0755 || return 1$/\t[ ! -e "$RUNROOT" ] || runroot_capped || return 1\n&/' "$tmp/init" >"$tmp/init-mountfirst"
grep -q '|| runroot_capped || return 1$' "$tmp/init-mountfirst" || { echo 'B4-R1: the plant (an existing run root mounted on before its checks) was not made'; exit 1; }
expect user-init-mount-first-fails 1 'mounted on before it was refused|a mount was made at the planted symlink' "$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-mountfirst" --work "$tmp/w6g10"
# The init step's tools are the applets of the rootfs's busybox: the fake busybox was asked for
# ls and awk (and for ln by the shim), and a rootfs without the awk applet fails the step
# although the PC has an awk.
: >"$tmp/applets.log"
expect user-init-tools-from-rootfs 0 "init step tools: 3 applets of the rootfs's busybox, nothing of the PC" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6g8"
expect user-init-applets-were-called 0 '^3$' sh -c "sort -u '$tmp/applets.log' | wc -l"
expect user-init-no-awk-applet-fails 1 "the rootfs links no busybox applet 'awk'" \
	"$USER_SH" --rootfs "$tmp/root-noawk" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6g9"
expect user-init-symlink-refused 0 'planted symlink at the run folder refused' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/w6l"
expect user-init-symlink-followed-fails 1 'was not refused' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-nosym" --work "$tmp/w6n"
expect user-init-differs 1 '^-procd_set_param respawn 3600 30 0' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-bad" --work "$tmp/w7"

# RT-1043a3 A3-R01: each namespace word put back into the jail, and each dropped parameter put
# back, fails user:init (the want-file is replaced by the record itself, so only the word check
# can catch it).
init_case() {
	local name=$1 expr=$2 pat=$3
	sed "$expr" "$tmp/init" >"$tmp/init-$name"
	run_rec "$tmp/init-$name" "$tmp/want-$name"
	expect "user-init-$name" 1 "$pat" env NMB_QEMU_INIT_WANT="$tmp/want-$name" \
		"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-$name" --work "$tmp/wi-$name"
}
# run_rec INIT OUT: the shim's record of INIT (with good id fixtures), as the want-file of a case.
run_rec() {
	local e="$tmp/etc-rec"
	mkdir -p -- "$e"
	printf 'nmb:x:372:372:nmb:/var/run/nmb:/bin/false\n' >"$e/passwd"
	printf 'nmb:x:372:\n' >"$e/group"
	NMB_SHIM_RUNDIR="$tmp/rec-rundir" NMB_SHIM_ETC=$e NMB_SHIM_PATH=$PATH bash "$HERE/qemu-init-shim.sh" "$1" 2>&1 |
		sed "s|$tmp/rec-rundir|/tmp/nmb|g" >"$2" || true
}
for w in log procfs sysfs ubus ronly netns userns cgroupsns; do
	init_case "ns-$w" "s/procd_add_jail nmbd-jail requirejail/procd_add_jail nmbd-jail $w requirejail/" "namespace option '$w'"
done
init_case mount-back 's|^\tprocd_add_jail nmbd-jail requirejail$|&\n\tprocd_add_jail_mount /etc/passwd|' 'dropped parameter'
init_case seccomp-back 's|^\tprocd_set_param no_new_privs 1$|&\n\tprocd_set_param seccomp /etc/seccomp/nmbd.json|' 'dropped parameter'
init_case env-back 's|^\tprocd_set_param no_new_privs 1$|&\n\tprocd_set_param env GOGC=50|' 'dropped parameter'
# A3-R02: each required line removed in turn; the jail renamed back to nmbd.
init_case no-user '/^\tprocd_set_param user nmb$/d' 'required line missing: procd_set_param user nmb'
init_case no-group '/^\tprocd_set_param group nmb$/d' 'required line missing: procd_set_param group nmb'
init_case no-nnp '/^\tprocd_set_param no_new_privs 1$/d' 'required line missing: procd_set_param no_new_privs'
init_case no-caps '/^\tprocd_set_param capabilities /d' 'required line missing: procd_set_param capabilities'
init_case no-requirejail 's/nmbd-jail requirejail/nmbd-jail/' 'required line missing: procd_add_jail'
init_case jail-named-nmbd 's/nmbd-jail requirejail/nmbd requirejail/' 'required line missing: procd_add_jail'
# A3-R29: start_service refuses the bad id fixtures; with the check removed it does not.
expect user-init-ids-refused 0 "id fixture 'missing' refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init" --work "$tmp/wid"
sed 's/^\tids_ok || return 1$/\t:/' "$tmp/init" >"$tmp/init-noids"
expect user-init-ids-check-removed 1 "id fixture 'uid' not refused" \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-noids" --work "$tmp/wid2"
# A3-R22, A3-R30: the old respawn and START are caught by the want-file.
sed 's/^START=99$/START=95/' "$tmp/init" >"$tmp/init-start95"
expect user-init-start-95 1 '^-USE_PROCD=1 START=99' \
	"$USER_SH" --rootfs "$root" --bin "$tmp/nmbd" --init "$tmp/init-start95" --work "$tmp/w7s"

printf "partial: %s of %s failed\n" "$failed" "$cases"
