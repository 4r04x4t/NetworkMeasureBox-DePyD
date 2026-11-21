#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2154,SC2034 # "check && pass || fail": pass is a printf and never
# fails; sourced: T, R, HERE, ROOTFS, rc and the helpers are the self-test's, and its run reads renv
# The second half of key-login-selftest.sh (sourced by it; third check of 2026-11-20): the image's
# dropbear options (M1), the steps that had no failing case (m10a, m10b), stale work folders and
# signals (m9); fourth check: the start link in /etc/rc.d (case_boot_link), and three rules of
# init_flags (case_init_rules). Each rule has a case, and a planted copy of the login test without the rule that
# the case then catches.
set -euo pipefail

readonly WORK_MARKER=.nmb-login-test-folder
readonly WORK_TEXT='work folder of the NMB login test (tools/router/key-login-test.sh)'

# fakes: ssh-keygen and ssh, first in PATH. FAKE_CONTROL=KEYFILE: the "made-up" key of step 4 is
# that key pair. FAKE_FP=PUBFILE: the fingerprint asked for is that file's. FAKE_SSH_HOLD=FILE:
# ssh writes its pid there and sleeps.
fakes() {
	cat >"$T/fakebin/ssh-keygen" <<EOF
#!/usr/bin/env bash
if [ -n "\${FAKE_CONTROL:-}" ] && [ "\${*: -2}" = '-f control' ]; then
	cp -- "\$FAKE_CONTROL" control && cp -- "\$FAKE_CONTROL.pub" control.pub && chmod 0600 control
	exit
fi
if [ -n "\${FAKE_FP:-}" ] && [ "\$1" = -l ]; then exec $(command -v ssh-keygen) -l -f "\$FAKE_FP"; fi
exec $(command -v ssh-keygen) "\$@"
EOF
	cat >"$T/fakebin/ssh" <<EOF
#!/usr/bin/env bash
if [ -n "\${FAKE_SSH_HOLD:-}" ]; then
	echo "\$\$" >"\$FAKE_SSH_HOLD"
	exec sleep 60
fi
exec $(command -v ssh) "\$@"
EOF
	chmod 0755 -- "$T/fakebin/ssh-keygen" "$T/fakebin/ssh"
}

# with_option TEXT: the image's dropbear config with one option line replaced or added.
with_option() {
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
	sed -i "/option ${1%% *} /d" "$R/etc/config/dropbear"
	printf '\toption %s\n' "$1" >>"$R/etc/config/dropbear"
}

# case_init_options (M1): what the image's own init script would do with its dropbear config.
case_init_options() {
	local old o name
	# the old test: three options read by sed, the rest of the init script not asked
	# shellcheck disable=SC2016 # a line of the script, not expanded here
	old=$(planted fixed-flags 's|^\tinit_flags$|\tflags=(-F -E -s -g -b /etc/banner.ssh)|')
	while IFS='|' read -r name o text; do
		with_option "$o"
		refused "$name" "$text"
		run "$old" --
		[ "$rc" -eq 0 ] && pass "plant-fixed-flags-passes-$name" || fail "plant-fixed-flags-passes-$name" "rc $rc: $(head -c 300 "$T/out")"
	done <<'EOF'
dropbear-disabled-refused|enable '0'|the image has enable '0': no ssh server would start
root-login-off-refused|RootLogin '0'|the image has RootLogin '0'
other-port-refused|Port '2222'|the image has Port '2222'
interface-set-refused|Interface 'lan'|the image has Interface 'lan'
EOF
	with_option "BannerFile '/etc/banner.none'"
	refused banner-file-missing-refused "the image's init script refuses /etc/config/dropbear"
	with_option "MaxAuthTries 'many'"
	refused option-value-not-valid-refused "the image's init script refuses /etc/config/dropbear"
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
	printf "config dropbear\n\toption Port '2200'\n" >>"$R/etc/config/dropbear"
	refused second-section-refused 'exactly one dropbear section'
	# an option the init script turns into an argument is passed on to the test's dropbear
	with_option "GatewayPorts '1'"
	passes init-script-arguments-passed-on "0. the image's init script starts one dropbear at boot"
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
}

# case_boot_link (fourth check, M1): an image whose dropbear is not enabled at boot is refused:
# no start link in /etc/rc.d, the stop link alone, a start link to another init script, a copy
# of the init script in place of the link. The planted copy without the rule passes each.
case_boot_link() {
	local p name how link="$R/etc/rc.d/S19dropbear"
	[ -L "$link" ] && [ "$(readlink -- "$link")" = ../init.d/dropbear ] && [ -L "$R/etc/rc.d/K50dropbear" ] ||
		{ echo 'the rootfs has no S19dropbear and K50dropbear links' >&2; exit 2; }
	p=$(planted no-boot-link-rule '/^\tboot_link$/d')
	while IFS='|' read -r name how text; do
		rm -f -- "$link"
		case "$how" in
		none) mv -- "$R/etc/rc.d/K50dropbear" "$T/K50dropbear" ;;
		stop-only) ;;
		other) ln -s ../init.d/cron "$link" ;;
		copy) cp -- "$R/etc/init.d/dropbear" "$link" ;;
		esac
		refused "$name" "$text"
		run "$p" --
		[ "$rc" -eq 0 ] && pass "plant-no-boot-link-rule-passes-$name" || fail "plant-no-boot-link-rule-passes-$name" "rc $rc: $(head -c 300 "$T/out")"
		[ ! -e "$T/K50dropbear" ] || mv -- "$T/K50dropbear" "$R/etc/rc.d/K50dropbear"
	done <<'EOF2'
start-link-missing-refused|none|the image has no start link /etc/rc.d/S??dropbear
only-the-stop-link-refused|stop-only|the image has no start link /etc/rc.d/S??dropbear
start-link-to-another-file-refused|other|/etc/rc.d/S19dropbear is not a link to ../init.d/dropbear
start-link-a-copy-refused|copy|/etc/rc.d/S19dropbear is not a link to ../init.d/dropbear
EOF2
	rm -f -- "$link"
	ln -s ../init.d/dropbear "$link"
}

# scn_argv SCRIPT WANT: the login test is held at its first client; the dropbear it started (the
# process whose root is the work folder's copy) must have been given exactly the arguments WANT
# after its name. Then the test is ended as in scn_term.
scn_argv() {
	local ok=0 q got=''
	start_held "$1" || return 1
	for q in $(inner_pids); do
		got="$got$(tr '\0' ' ' <"/proc/$q/cmdline" 2>/dev/null || true)|"
	done
	case "$got" in *"/usr/sbin/dropbear $2 |"*) ;; *) ok=1 ;; esac
	kill -TERM "$tpid"
	wait "$tpid" 2>/dev/null || true
	for q in "${inner[@]}"; do kill -KILL "$q" 2>/dev/null || true; done
	while alive "${inner[@]}"; do sleep 0.2; done
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	[ "$ok" -eq 0 ] || printf 'argv of the started dropbear: %s\nwanted after its name: %s\n' "$got" "$2" >"$T/out"
	return "$ok"
}

# case_init_rules (fourth check, M3): three rules of init_flags that no case could fail.
# (i) what the init script gives is what the started dropbear gets: its argv is read. (ii) an
# argument the test does not know fails it. (iii) RootPasswordAuth on is refused.
case_init_rules() {
	local p o want
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
	for o in "GatewayPorts '1'" "IdleTimeout '600'" "RecvWindowSize '65536'"; do printf '\toption %s\n' "$o" >>"$R/etc/config/dropbear"; done
	want="-E -F -s -a -g -b /etc/banner.ssh -I 600 -K 300 -T 3 -W 65536 -r /tmp/hostkey -P /tmp/dropbear.pid -p 127.0.0.1:22022"
	passes init-script-arguments-accepted-by-the-dropbear "0. the image's init script starts one dropbear at boot"
	scn_argv "$HERE/key-login-test.sh" "$want" && pass init-script-arguments-in-the-argv-of-the-dropbear ||
		fail init-script-arguments-in-the-argv-of-the-dropbear "$(head -c 600 "$T/out")"
	# shellcheck disable=SC2016 # lines of the script, not expanded here
	p=$(planted arguments-not-passed-on 's/^\t\t-F | -a) flags+=("\$a") ;;$/\t\t-F) flags+=("$a") ;;\n\t\t-a) : ;;/;s/^\t\t-b | -I | -K | -T | -W) i=\$((i + 1)); flags+=("\$a" "\${args\[\$i\]:-}") ;;$/\t\t-b | -I | -K | -T | -W) i=$((i + 1)) ;;/')
	! scn_argv "$p" "$want" && grep -qF '/usr/sbin/dropbear -E -F -s -g -r /tmp/hostkey ' "$T/out" && pass plant-arguments-not-passed-on-caught ||
		fail plant-arguments-not-passed-on 'the case did not see the plant'
	run "$p" --
	[ "$rc" -eq 0 ] && pass plant-arguments-not-passed-on-passes-by-exit-status || fail plant-arguments-not-passed-on-passes-by-exit-status "rc $rc: $(head -c 300 "$T/out")"
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
	# (ii) the image's init script gives one argument more (-j: no local port forwarding)
	# shellcheck disable=SC2016 # a line of the init script, not expanded here
	sed -i 's/^\tappend_ports "${ipaddrs}" "${Port}"$/&\n\tprocd_append_param command -j/' "$R/etc/init.d/dropbear"
	grep -q 'procd_append_param command -j$' "$R/etc/init.d/dropbear" || { echo 'the init script of the rootfs has no append_ports line' >&2; exit 2; }
	refused unknown-argument-refused "gives dropbear the argument '-j', which this test does not know"
	p=$(planted unknown-argument-ignored "s/^\t\t\*) die \"the image's init script gives dropbear the argument .*$/\t\t*) : ;;/")
	run "$p" --
	[ "$rc" -eq 0 ] && pass plant-unknown-argument-ignored-passes || fail plant-unknown-argument-ignored-passes "rc $rc: $(head -c 300 "$T/out")"
	cp -- "$ROOTFS/etc/init.d/dropbear" "$R/etc/init.d/dropbear"
	# (iii)
	with_option "RootPasswordAuth 'on'"
	refused root-password-login-on-refused 'the image has RootPasswordAuth on'
	# shellcheck disable=SC2016 # a line of the script, not expanded here
	p=$(planted root-password-rule-dropped '/^\t\[ "\$has_g" -eq 1 \] || die .the image has RootPasswordAuth on.$/d')
	run "$p" --
	[ "$rc" -eq 0 ] && pass plant-root-password-rule-dropped-passes || fail plant-root-password-rule-dropped-passes "rc $rc: $(head -c 300 "$T/out")"
	cp -- "$HERE/image-files/etc/config/dropbear" "$R/etc/config/dropbear"
}

# case_steps (m10a, m10b): step 4 sees a key the dropbear accepts; step 2 compares the fingerprint.
case_steps() {
	local p
	renv=(FAKE_CONTROL="$T/k/ed")
	refused control-step-sees-an-accepted-key 'the image dropbear accepts a key that is not staged'
	p=$(planted control-step-blind '/Server accepts key. control.log || die /d')
	run "$p" --
	[ "$rc" -eq 0 ] && pass plant-control-step-blind-passes || fail plant-control-step-blind-passes "rc $rc: $(head -c 300 "$T/out")"
	renv=(FAKE_FP="$T/k/other.pub")
	refused fingerprint-compared-in-step-2 'does NOT accept the staged key'
	# shellcheck disable=SC2016 # a line of the script, not expanded here
	p=$(planted no-fingerprint-compare '/^\tgrep -qF " \$fp " staged.log || accepted=0$/d')
	run "$p" --
	[ "$rc" -eq 1 ] && grep -q '^2\. the image dropbear accepts the staged key' "$T/out" && pass plant-no-fingerprint-compare-passes-step-2 ||
		fail plant-no-fingerprint-compare-passes-step-2 "rc $rc: $(head -c 300 "$T/out")"
	renv=()
}

# work_dir NAME [MARKER-TEXT]: a folder in TMPDIR as a killed run would have left it.
work_dir() {
	mkdir -p -- "$T/tmp/$1/r"
	echo left >"$T/tmp/$1/r/x"
	[ "$#" -lt 2 ] || printf '%s\n' "$2" >"$T/tmp/$1/$WORK_MARKER"
}

# scn_work SCRIPT: removed: a folder with the marker that nobody holds. Kept: one a live process
# holds, one without the marker, one with another marker text, one whose name mktemp cannot have
# given, a link to a folder that has it all. When the holder is gone the next run removes its folder.
scn_work() {
	local left ok=0 hpid
	work_dir nmb-login.FREEfree "$WORK_TEXT"
	work_dir nmb-login.HELDheld "$WORK_TEXT"
	work_dir nmb-login.NOMARKER
	work_dir nmb-login.OTHERTXT 'something else'
	work_dir nmb-login.short "$WORK_TEXT"
	work_dir elsewhere "$WORK_TEXT"
	ln -s -- "$T/tmp/elsewhere" "$T/tmp/nmb-login.LINKlink"
	rm -f -- "$T/held"
	bash -c 'exec 7<"$1"; flock -n 7 && : >"$2"; exec sleep 120' _ "$T/tmp/nmb-login.HELDheld" "$T/held" &
	hpid=$!
	until [ -e "$T/held" ]; do sleep 0.1; done
	run "$1" --
	left=$(find "$T/tmp" -mindepth 1 -maxdepth 1 -printf '%f\n' | LC_ALL=C sort | paste -sd' ' -)
	[ "$rc" -eq 0 ] && [ "$left" = 'elsewhere nmb-login.HELDheld nmb-login.LINKlink nmb-login.NOMARKER nmb-login.OTHERTXT nmb-login.short' ] &&
		[ -f "$T/tmp/elsewhere/r/x" ] || ok=1
	[ "$ok" -eq 0 ] || printf 'rc %s, left in TMPDIR: %s\n' "$rc" "$left" >>"$T/out"
	kill -KILL "$hpid"
	wait "$hpid" 2>/dev/null || true
	run "$1" --
	[ "$rc" -eq 0 ] && [ ! -e "$T/tmp/nmb-login.HELDheld" ] || ok=1
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	return "$ok"
}

# scn_work_owner SCRIPT: a folder with the right name and marker of another user stays (uid 372
# inside a user namespace where the test is root and could remove it).
scn_work_owner() {
	local ok=0
	work_dir nmb-login.OTHERusr "$WORK_TEXT"
	rc=0
	# shellcheck disable=SC2016 # expanded by the inner shell
	env TMPDIR="$T/tmp" PATH="$T/fakebin:$PATH" unshare --map-auto --map-root-user bash -c 'd=$1 kept=$2; shift 2; chown -R 372:372 "$d" || exit 97
		rc=0; "$@" || rc=$?; [ ! -f "$d/r/x" ] || echo kept >"$kept"; rm -rf -- "$d"; exit "$rc"' \
		_ "$T/tmp/nmb-login.OTHERusr" "$T/kept" "$1" --rootfs "$R" --ipktool "$IPKTOOL" >"$T/out" 2>&1 || rc=$?
	[ "$rc" -eq 0 ] && [ "$(cat "$T/kept" 2>/dev/null)" = kept ] || ok=1
	rm -f -- "$T/kept"
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	return "$ok"
}

case_work_folders() {
	local p
	scn_work "$HERE/key-login-test.sh" && pass stale-work-folders-only-the-tests-own || fail stale-work-folders-only-the-tests-own "$(tail -c 300 "$T/out")"
	scn_work_owner "$HERE/key-login-test.sh" && pass stale-work-folder-other-user-kept || fail stale-work-folder-other-user-kept "rc $rc: $(tail -c 300 "$T/out")"
	# shellcheck disable=SC2016 # lines of the script, not expanded here
	{
		p=$(planted work-lock-ignored '/^\tflock -w "\$2" 7 || exit 1$/d')
		! scn_work "$p" && pass plant-work-lock-ignored-caught || fail plant-work-lock-ignored 'the case did not see the plant'
		p=$(planted work-no-marker-rule '/^\t\[ -f "\$1\/\$WORK_MARKER" \] && \[ ! -L "\$1\/\$WORK_MARKER" \] || return 1$/d;s/^\t\[ "\$(cat -- "\$1\/\$WORK_MARKER")" = "\$WORK_MARKER_TEXT" \]$/\t:/')
		! scn_work "$p" && pass plant-work-no-marker-rule-caught || fail plant-work-no-marker-rule 'the case did not see the plant'
		p=$(planted work-any-name '/^\t\[\[ "\${1##\*\/}" =~ \$WORK_NAME_RE \]\] || return 1$/d')
		! scn_work "$p" && pass plant-work-any-name-caught || fail plant-work-any-name 'the case did not see the plant'
		p=$(planted work-any-owner '/^\t\[ "\$(stat -c %u -- "\$1")" = "\$(id -u)" \] || return 1$/d')
		! scn_work_owner "$p" && pass plant-work-any-owner-caught || fail plant-work-any-owner 'the case did not see the plant'
	}
}

# inner_pids: the processes that run inside the copy of a work folder (their root is its r/).
inner_pids() {
	local p
	for p in /proc/[0-9]*; do
		[[ "$(readlink -- "$p/root" 2>/dev/null)" == "$T"/tmp/nmb-login.*/r ]] && printf '%s\n' "${p#/proc/}"
	done
	return 0
}
alive() {
	local p
	for p in "$@"; do ! kill -0 "$p" 2>/dev/null || return 0; done
	return 1
}

# start_held SCRIPT: the login test in the background; its first ssh sleeps (hold pid in $T/hold).
start_held() {
	local n=0
	rm -f -- "$T/hold"
	env FAKE_SSH_HOLD="$T/hold" TMPDIR="$T/tmp" PATH="$T/fakebin:$PATH" "$1" --rootfs "$R" --ipktool "$IPKTOOL" >"$T/out" 2>&1 &
	tpid=$!
	until [ -s "$T/hold" ]; do
		sleep 0.2
		n=$((n + 1))
		[ "$n" -lt 300 ] && kill -0 "$tpid" 2>/dev/null || return 1
	done
	mapfile -t inner < <(inner_pids; cat "$T/hold")
}

# scn_term SCRIPT: SIGTERM while the image's dropbear runs and a client waits: the test ends with
# 143, and when it has ended no process of the inner part lives and the folder is gone.
scn_term() {
	local ok=0 q
	start_held "$1" || return 1
	[ "${#inner[@]}" -ge 2 ] || return 1
	kill -TERM "$tpid"
	rc=0
	wait "$tpid" || rc=$?
	[ "$rc" -eq 143 ] && ! alive "${inner[@]}" && [ -z "$(ls -A "$T/tmp")" ] || ok=1
	[ "$ok" -eq 0 ] || printf 'rc %s, alive: %s, left: %s\n' "$rc" "$(alive "${inner[@]}" && echo yes || echo no)" "$(ls -A "$T/tmp")" >>"$T/out"
	for q in "${inner[@]}"; do kill -KILL "$q" 2>/dev/null || true; done
	while alive "${inner[@]}"; do sleep 0.2; done
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	return "$ok"
}

# scn_kill: SIGKILL: no trap runs. The folder stays while the inner part lives (it holds the
# lock: the next run leaves it and says so), and the first run after its end removes it.
scn_kill() {
	local ok=0 d q
	start_held "$HERE/key-login-test.sh" || return 1
	kill -KILL "$tpid"
	wait "$tpid" 2>/dev/null || true
	run --
	d=$(find "$T/tmp" -mindepth 1 -maxdepth 1 -name 'nmb-login.*')
	[ "$rc" -eq 0 ] && [ -d "$d" ] && grep -q '^left a work folder that a running process holds' "$T/out" || ok=1
	for q in "${inner[@]}"; do kill -KILL "$q" 2>/dev/null || true; done
	until flock -n "$d" true; do sleep 0.2; done
	run --
	[ "$rc" -eq 0 ] && [ -z "$(ls -A "$T/tmp")" ] && grep -q '^removed a stale work folder of the login test' "$T/out" || ok=1
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	return "$ok"
}

case_signals() {
	local p
	scn_term "$HERE/key-login-test.sh" && pass sigterm-ends-the-inner-part-then-removes-the-folder ||
		fail sigterm-ends-the-inner-part-then-removes-the-folder "$(tail -c 300 "$T/out")"
	p=$(planted term-leaves-inner '/^outer_cleanup() {$/{n;d}')
	! scn_term "$p" && pass plant-term-leaves-inner-caught || fail plant-term-leaves-inner 'the case did not see the plant'
	scn_kill && pass stale-work-folder-after-sigkill || fail stale-work-folder-after-sigkill "rc $rc: $(tail -c 300 "$T/out")"
}
