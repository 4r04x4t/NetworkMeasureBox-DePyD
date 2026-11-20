#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2154 # "check && pass || fail": pass is a printf and never fails;
# sourced: T, RECIPE, a, rc, rpid, cur_out and the helpers are the self-test's
# The third part of imagebuilder-selftest.sh (sourced by it; third check of 2026-11-20): the
# publish rules that had no failing case. A scenario takes the recipe to run and returns 0 when
# it behaved as it must; each is run with the recipe and with planted copies (case_publish_plants).
# The rule above all: whenever COMPLETE lies in --out, the set under it is whole (set_sound):
# checked while a run is stopped at each step of publishing and after it was killed there.
set -euo pipefail

# set_sound DIR: no COMPLETE, or one that names the SHA256SUMS beside it, with every listed file
# there and equal.
set_sound() {
	[ -e "$1/COMPLETE" ] || return 0
	[ -f "$1/SHA256SUMS" ] && [ "$(cat "$1/COMPLETE")" = "nmb image set complete, sha256sums $(sha256sum <"$1/SHA256SUMS" | cut -d' ' -f1)" ] &&
		(cd -- "$1" && sha256sum --check --quiet --strict SHA256SUMS >/dev/null 2>&1)
}

# clear_tmp: what killed runs left in the test's TMPDIR (their staging folders).
clear_tmp() {
	chmod -R u+w -- "$T/tmp" 2>/dev/null || true
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

# wait_hold N: the run is stopped at its spec number N (1 when it ended before that).
wait_hold() {
	local n=0
	until [ -s "$T/make.hold.$1" ]; do
		sleep 0.1
		n=$((n + 1))
		[ "$n" -lt 600 ] && kill -0 "$rpid" 2>/dev/null || return 1
	done
}

# kill_held N: SIGKILL to the recipe and to the tool it waits for; no trap runs.
kill_held() {
	kill -KILL "$rpid" "$(cat "$T/make.hold.$1")" 2>/dev/null || true
	{ wait "$rpid" || true; } 2>/dev/null
}

# end_held N: the stopped tool goes on; rc is the recipe's exit status.
end_held() {
	: >"$T/make.release.$1"
	rc=0
	wait "$rpid" || rc=$?
}

# scn_kill_publish RECIPE: a run into a folder with an older complete set is stopped at each
# step of publishing (before and after the removal of the old COMPLETE, after each other removal,
# after each rename, before the last one) and killed there with SIGKILL. At the stop and after
# the kill COMPLETE never stands over a missing or differing file ("@" is the folder).
scn_kill_publish() {
	local st o n=0 img='openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1'
	for st in 'rm|@/COMPLETE|before' 'rm|@/COMPLETE|after' 'rm|@/SHA256SUMS|after' 'rm|@/older-factory.bin|after' 'rm|@/older.manifest|after' \
		"mv|@/$img-squashfs-sysupgrade.bin|after" "mv|@/$img-squashfs-factory.bin|after" "mv|@/$img.manifest|after" 'mv|@/build.log|after' \
		'mv|@/LOGIN-TEST|after' 'mv|@/SHA256SUMS|after' 'mv|@/COMPLETE|before' 'mv|@/COMPLETE|after'; do
		n=$((n + 1))
		o="$T/out-kill-$RANDOM-$n"
		older_set "$o"
		if ! start_held "$1" "$o" "${st//@/$o}"; then
			printf 'step %s: never reached\n' "$st" >>"$T/run.held.out"
			{ wait "$rpid" || true; } 2>/dev/null
			clear_tmp
			return 1
		fi
		set_sound "$o" || { printf 'step %s: COMPLETE over a broken set while the run is stopped: %s\n' "$st" "$(names_in "$o")" >>"$T/run.held.out"; n=0; }
		kill_held 1
		[ "$n" -eq 0 ] || set_sound "$o" || { printf 'step %s: COMPLETE over a broken set after SIGKILL: %s\n' "$st" "$(names_in "$o")" >>"$T/run.held.out"; n=0; }
		clear_tmp
		[ "$n" -ne 0 ] || return 1
	done
}

# scn_copy_verified RECIPE: the copy of an image into .incoming is wrong and cp reports nothing
# (100 bytes only; one byte changed): the run fails for that reason, the older set is untouched,
# nothing of the new one is left.
scn_copy_verified() {
	local kind o before
	for kind in 'short|has another size than the checked file' 'flip|a file in --out differs from the checked one'; do
		o="$T/out-copy-$RANDOM"
		older_set "$o"
		before=$(sha256sum "$o"/*)
		args_for "$o"
		recipe FAKE_CP="${kind%%|*}" -- "$1" "${a[@]}"
		[ "$rc" -eq 1 ] && /usr/bin/grep -qF -- "${kind#*|}" "$T/run.out" && [ "$before" = "$(sha256sum "$o"/*)" ] &&
			[ "$(names_in "$o")" = 'COMPLETE SHA256SUMS older-factory.bin older.manifest' ] && ! staging_left || return 1
	done
}

# scn_term_old RECIPE: SIGTERM while the old set is being removed (its COMPLETE and one image are
# gone): the run removes the rest, so the folder is empty and the next run takes it.
scn_term_old() {
	local o="$T/out-termold-$RANDOM"
	older_set "$o"
	start_held "$1" "$o" "rm|$o/older-factory.bin|after" || return 1
	kill -TERM "$rpid"
	end_held 1
	[ "$rc" -eq 143 ] && [ -z "$(names_in "$o")" ] && ! staging_left || return 1
	run_std "$o"
	[ "$rc" -eq 0 ] && complete_set "$o"
}

# scn_term_done RECIPE: SIGTERM after the last rename (COMPLETE is in place, .incoming not yet
# removed): the set is finished and stays; the run still ends with 143.
scn_term_done() {
	local o="$T/out-termdone-$RANDOM"
	start_held "$1" "$o" "rmdir|$o/.incoming.|before" || return 1
	kill -TERM "$rpid"
	end_held 1
	[ "$rc" -eq 143 ] && complete_set "$o" && ! staging_left
}

# scn_cleanup_order RECIPE: the one way to see the order in which a run takes back what it
# renamed: cmp is made to call the COMPLETE in --out different from the staged one, so a SIGTERM
# after the last rename removes the set; the run is stopped after its first removal and killed.
# COMPLETE must be what went first.
scn_cleanup_order() {
	local o="$T/out-order-$RANDOM" ok=0
	start_held "$1" "$o" "rmdir|$o/.incoming.|before rm|$o/|after" FAKE_CMP_OUT=1 || return 1
	kill -TERM "$rpid"
	: >"$T/make.release.1"
	if wait_hold 2; then
		set_sound "$o" || ok=1
		kill_held 2
		set_sound "$o" || ok=1
	else
		{ wait "$rpid" || true; } 2>/dev/null
		ok=1
	fi
	clear_tmp
	return "$ok"
}

# scn_out_lock RECIPE: the forced interleaving of the third check: run A has passed the content
# check of an empty --out and is about to make .incoming; run B into the same folder must end
# with exit 2 before it builds; A then finishes its set.
scn_out_lock() {
	local o="$T/out-lock2-$RANDOM" ok=0
	start_held "$1" "$o" "mkdir|$o/.incoming.|before" || return 1
	args_for "$o"
	recipe -- "$1" "${a[@]}"
	[ "$rc" -eq 2 ] && /usr/bin/grep -q 'is in use by another run of the recipe' "$T/run.out" && ! /usr/bin/grep -q '^building' "$T/run.out" || ok=1
	end_held 1
	[ "$rc" -eq 0 ] && complete_set "$o" || ok=1
	return "$ok"
}

# login_line OUT TEXT: the set in OUT says TEXT about the login test, in a file SHA256SUMS covers.
login_line() {
	[ "$rc" -eq 0 ] && complete_set "$1" && [ "$(cat "$1/LOGIN-TEST")" = "LOGIN-TEST: $2" ] && /usr/bin/grep -q '^[0-9a-f]\{64\}  LOGIN-TEST$' "$1/SHA256SUMS"
}

# scn_login_recorded RECIPE: the set tells what the login test showed; without the test the
# WARNING is the last line of the run.
scn_login_recorded() {
	local o="$T/out-rec-$RANDOM"
	args_for "$o-a"
	recipe -- "$1" "${a[@]}"
	login_line "$o-a" 'passed (steps 1-4)' && [[ "$(tail -n 1 "$T/run.out")" != WARNING* ]] || return 1
	args_for "$o-b"
	recipe -- "$1" "${a[@]}" --login-identity "$T/keys/priv"
	login_line "$o-b" 'passed (real login)' || return 1
	args_for "$o-c"
	recipe -- "$1" "${a[@]}" --no-login-test
	login_line "$o-c" skipped && [[ "$(tail -n 1 "$T/run.out")" == 'WARNING: --no-login-test: nothing has shown'* ]]
}

case_publish() {
	check sigkill-at-each-publish-step-complete-never-over-a-broken-set scn_kill_publish "$RECIPE"
	check copy-into-incoming-verified-by-size-and-sha256 scn_copy_verified "$RECIPE"
	check sigterm-during-old-set-removal-ends-empty scn_term_old "$RECIPE"
	check sigterm-after-the-last-rename-keeps-the-set scn_term_done "$RECIPE"
	check cleanup-removes-complete-first scn_cleanup_order "$RECIPE"
	check second-run-into-the-same-out-refused scn_out_lock "$RECIPE"
	check login-test-recorded-in-the-set scn_login_recorded "$RECIPE"
}

# case_publish_plants: each planted recipe drops one publish rule; the scenario must see it.
# shellcheck disable=SC2016 # the sed texts are recipe lines
case_publish_plants() {
	local main=imagebuilder.sh out=imagebuilder-out.sh
	planted_scn copy-size-not-checked $out '/has another size than the checked file/d' scn_copy_verified
	planted_scn copy-hash-not-checked $out '/a file in --out differs from the checked one/d' scn_copy_verified
	planted_scn complete-renamed-first $out 's|^\tfor f in "\${names\[@\]}" "\$SET_SUMS" "\$SET_DONE"; do$|\tfor f in "$SET_DONE" "${names[@]}" "$SET_SUMS"; do|' scn_kill_publish
	planted_scn old-complete-removed-last $out 's|^\tfor f in \${old_set\[@\]:+"\$SET_DONE"} "\${old_set\[@\]}"; do rm -f -- "\$out/\$f"; done$|\tfor f in "${old_set[@]}"; do [ "$f" = "$SET_DONE" ] \|\| rm -f -- "$out/$f"; done; rm -f -- "$out/$SET_DONE"|' scn_kill_publish
	planted_scn old-rest-left-on-signal $out 's/^\t\tfor f in "\${old_set\[@\]}"; do rm -f -- "\$out\/\$f"; done$/\t\t:/' scn_term_old
	planted_scn finished-set-removed-on-signal $out 's/ \&\& ! set_finished; then$/; then/' scn_term_done
	planted_scn cleanup-complete-not-first $out '/^\t\tcase " \${published\[\*\]} " in /d' scn_cleanup_order
	planted_scn out-not-locked $out '/^\tflock -n 9 || die /d' scn_out_lock
	planted_scn login-result-always-passed $main "s/^\tlogin_result=skipped\$/\tlogin_result='passed (steps 1-4)'/" scn_login_recorded
	planted_scn no-login-warning-not-last $main '/^\tpublish$/{n;d}' scn_login_recorded
	planted_scn login-line-outside-the-sums $out 's/ build.log "\$SET_LOGIN")$/ build.log)/' scn_login_recorded
}
