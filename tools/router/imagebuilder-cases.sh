#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2154 # "check && pass || fail": pass is a printf and never fails;
# sourced: T, RECIPE, a, rc, ipk, ibsum, cur_out and the helpers are the self-test's
# The second half of imagebuilder-selftest.sh (sourced by it; re-check round of 2026-11-20): the
# lock file, --out and publishing, the login test, signals, stale staging folders, and the planted
# recipes. A scenario (scn_*) takes the recipe to run as its first argument and returns 0 when
# that recipe behaved as it must; a case runs it with the real recipe (must return 0), a plant
# runs it with a copy that has one rule removed (must NOT return 0: "the plant is caught").
set -euo pipefail

readonly MARKER=.nmb-image-recipe-staging
readonly MARKER_TEXT='staging folder of the NMB image recipe (tools/router/imagebuilder.sh)'
readonly LOCK_TEXT='differs from the pinned package set image-packages.lock'

check() {
	local name=$1
	shift
	if "$@"; then pass "$name"; else fail "$name" "rc $rc: $(head -c 300 "$T/run.out")"; fi
}

# committed_lock: the lock file of the tree (made from a real build, not used by the fake runs):
# rows of name, version, SHA-256, sorted and without a name twice; nmbd as the variable row;
# every package the recipe adds, none it removes; the ssh server, libc and the kernel.
committed_lock() {
	local rows="$T/lock.rows" p
	# a file, not a pipe: grep -q ends at its first match, and a writer that is still writing
	# then fails the pipeline under pipefail
	/usr/bin/grep -v '^#' "$HERE/image-packages.lock" >"$rows" || return 1
	LC_ALL=C sort -u -- "$rows" | cmp -s - "$rows" || return 1
	[ -z "$(cut -f1 -- "$rows" | uniq -d)" ] || return 1
	! /usr/bin/grep -qvE '^[A-Za-z0-9._+-]+	[A-Za-z0-9.~+-]+	[0-9a-f]{64}$|^nmbd	[*]	[*]$' "$rows" || return 1
	while IFS= read -r p; do
		/usr/bin/grep -q "^$p	" "$rows" || return 1
	done < <(printf 'dropbear\nlibc\nkernel\n'; awk -F'\t' '!/^#/ && $2 == "add" { print $1 }' "$TSV")
	while IFS= read -r p; do
		! /usr/bin/grep -q "^$p	" "$rows" || return 1
	done < <(awk -F'\t' '!/^#/ && $2 == "remove" { print $1 }' "$TSV")
	/usr/bin/grep -qx 'nmbd	[*]	[*]' "$rows"
}

# case_lock_first: without a lock file nothing is built for --out; --update-lock writes one into
# an empty --out and no image; the test's lock is that file, copied into the recipe's tree.
case_lock_first() {
	local l="$T/out-lock/image-packages.lock"
	committed_lock && pass committed-lock-form || fail committed-lock-form 'tools/router/image-packages.lock is missing or not in its form'
	refused_with lock-missing-refused 'image-packages.lock is missing' run_std "$T/out-nolock"
	args_for "$T/out-lock"
	recipe -- "$RECIPE" "${a[@]}" --update-lock
	if [ "$rc" -eq 0 ] && [ "$(names_in "$T/out-lock")" = image-packages.lock ] && [ "$(/usr/bin/grep -vc '^#' "$l")" -eq "$(($(/usr/bin/grep -c '^Package: ' "$T/list") + 3))" ] &&
		/usr/bin/grep -qx 'nmbd	[*]	[*]' "$l" && /usr/bin/grep -qx "dropbear	1-1	$(sha256sum <"$T/ib/dl/dropbear_1-1_mips_24kc.ipk" | cut -d' ' -f1)" "$l" &&
		/usr/bin/grep -qx "libc	1.2.3-4	$(echo libc | sha256sum | cut -d' ' -f1)" "$l" && /usr/bin/grep -qx "# ImageBuilder archive SHA-256: $ibsum" "$l" &&
		! staging_left && [ ! -e "$T/rt/tools/router/image-packages.lock" ]; then
		pass update-lock-writes-for-review
	else
		fail update-lock-writes-for-review "rc $rc, --out: $(names_in "$T/out-lock"): $(head -c 300 "$T/run.out")"
	fi
	cp -- "$l" "$T/rt/tools/router/image-packages.lock"
}

# scn_cache_types RECIPE: the build's dl/ held the cache's plain files only: not the link that
# lies in the cache's dl/ (with RECIPE, after a run of it; without, of the last run).
scn_cache_types() {
	[ -z "$1" ] || { args_for "$T/out-types-$RANDOM"; recipe -- "$1" "${a[@]}"; }
	! /usr/bin/grep -q '^linked_' "$T/make.dl" && /usr/bin/grep -q '^dropbear_1-1_mips_24kc.ipk f$' "$T/make.dl" &&
		! /usr/bin/grep -qv ' f$' "$T/make.dl"
}

# older_set DIR: a complete set of an earlier run with other file names, made by hand.
older_set() {
	mkdir -m 0700 -- "$1"
	echo 'older image' >"$1/older-factory.bin"
	echo 'older list' >"$1/older.manifest"
	(cd -- "$1" && sha256sum older-factory.bin older.manifest >SHA256SUMS)
	printf 'nmb image set complete, sha256sums %s\n' "$(sha256sum <"$1/SHA256SUMS" | cut -d' ' -f1)" >"$1/COMPLETE"
}

# scn_older_set RECIPE: an older complete set is replaced as a whole; no file of it stays.
scn_older_set() {
	local o="$T/out-older-$RANDOM"
	older_set "$o"
	args_for "$o"
	recipe -- "$1" "${a[@]}"
	[ "$rc" -eq 0 ] && complete_set "$o"
}

# scn_out_refused RECIPE: a folder that holds anything but one complete set is refused before
# anything is built, and nothing in it is touched.
scn_out_refused() {
	local kind o before
	for kind in stray-file no-complete extra-file incoming-left link wrong-complete; do
		o="$T/out-ref-$kind-$RANDOM"
		older_set "$o"
		case "$kind" in
		stray-file) find "$o" -mindepth 1 -delete; echo mine >"$o/notes.txt" ;;
		no-complete) rm -f -- "$o/COMPLETE" ;;
		extra-file) echo mine >"$o/notes.txt" ;;
		incoming-left) mkdir -- "$o/.incoming.123" ;;
		link) ln -s /etc/hostname "$o/link" ;;
		wrong-complete) echo 'nmb image set complete, sha256sums 0' >"$o/COMPLETE" ;;
		esac
		before=$(find "$o" -mindepth 1 -printf '%y %p\n' | sort; cat -- "$o"/*.* 2>/dev/null)
		args_for "$o"
		rm -f -- "$T/make.argv"
		recipe -- "$1" "${a[@]}"
		[ "$rc" -eq 2 ] && [ ! -e "$T/make.argv" ] && [ "$before" = "$(find "$o" -mindepth 1 -printf '%y %p\n' | sort; cat -- "$o"/*.* 2>/dev/null)" ] || {
			printf 'kind %s: rc %s\n' "$kind" "$rc" >>"$T/run.out"
			return 1
		}
	done
}

# scn_full_disk RECIPE: --out is a tmpfs with room for one of the two images (a mount of this
# test's own user and mount namespace): the run fails and leaves nothing there, no truncated
# image under a real name and no .incoming folder. The listing is taken inside the namespace.
scn_full_disk() {
	local o="$T/out-full-$RANDOM"
	mkdir -m 0700 -- "$o"
	args_for "$o"
	# shellcheck disable=SC2016 # expanded by the inner shell
	recipe -- unshare -rm bash -c 'o=$1 left=$2; shift 2; mount -t tmpfs -o size=8k,mode=0700 tmpfs "$o" || exit 97
		rc=0; "$@" || rc=$?; find "$o" -mindepth 1 -printf "%f %s\n" >"$left"; exit "$rc"' _ "$o" "$T/make.full" "$1" "${a[@]}"
	[ "$rc" -ne 0 ] && [ "$rc" -ne 97 ] && [ -f "$T/make.full" ] && [ ! -s "$T/make.full" ] &&
		/usr/bin/grep -q 'is the disk full' "$T/run.out" && ! staging_left
}

# start_held RECIPE OUT SPECS [ENV=VALUE...]: starts RECIPE; its publishing stops where the specs
# say (fake_hold); returns when the first stop is reached; rpid. Output in $T/run.held.out.
start_held() {
	local r=$1 o=$2 specs=$3
	shift 3
	rm -f -- "$T/make.pid" "$T"/make.held.* "$T"/make.hold.* "$T"/make.release.*
	args_for "$o"
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" HOME="$T/home" NMB_IPKTOOL="$T/bin/ipktool" FAKE_HOLD="$specs" "$@" \
		"$r" "${a[@]}" >"$T/run.held.out" 2>&1 &
	rpid=$!
	wait_make_sleeping
}

# term_held: SIGTERM to the recipe, then the end of the process it waits for (bash runs the trap
# when its foreground child has ended); rc is the recipe's exit status.
term_held() {
	kill -TERM "$rpid"
	kill -TERM "$(cat "$T/make.pid")"
	rc=0
	wait "$rpid" || rc=$?
}

# scn_term_copy RECIPE: SIGTERM while the second image is half copied into .incoming: the older
# set in --out is untouched, the half copy and its folder are gone.
scn_term_copy() {
	local o="$T/out-termcp-$RANDOM" before
	older_set "$o"
	before=$(sha256sum "$o"/*)
	start_held "$1" "$o" 'cp|/.incoming.*-squashfs-factory.bin|half' || return 1
	[ -n "$(find "$o" -name '.incoming.*')" ] || return 1
	term_held
	[ "$rc" -eq 143 ] && [ "$before" = "$(sha256sum "$o"/*)" ] && [ "$(names_in "$o")" = 'COMPLETE SHA256SUMS older-factory.bin older.manifest' ] && ! staging_left
}

# scn_term_rename RECIPE: SIGTERM between the renames (one image is in place, the other is not):
# nothing of the half set stays, and there is no COMPLETE.
scn_term_rename() {
	local o="$T/out-termmv-$RANDOM"
	start_held "$1" "$o" 'mv|/.incoming.*-squashfs-factory.bin|before' || return 1
	[ -n "$(find "$o" -maxdepth 1 -name '*-squashfs-sysupgrade.bin')" ] || return 1
	term_held
	[ "$rc" -eq 143 ] && [ -z "$(names_in "$o")" ] && ! staging_left
}

case_out() {
	check older-set-replaced-as-a-whole scn_older_set "$RECIPE"
	check out-with-other-files-refused scn_out_refused "$RECIPE"
	check full-disk-leaves-nothing scn_full_disk "$RECIPE"
	check sigterm-during-copy scn_term_copy "$RECIPE"
	check sigterm-between-renames scn_term_rename "$RECIPE"
	args_for "$T/out1"
	recipe -- "$RECIPE" "${a[@]}" --update-lock
	[ "$rc" -eq 2 ] && /usr/bin/grep -q 'needs an empty --out' "$T/run.out" && complete_set "$T/out1" && pass update-lock-needs-empty-out ||
		fail update-lock-needs-empty-out "rc $rc, --out holds: $(names_in "$T/out1")"
}

# scn_lock RECIPE VERSION BODY: the cache's feed list is another one, signed with the SAME feed
# key (a replayed older list: VERSION 0-9; a changed package file under the same version): the
# signature and the list's own hashes are right, the lock is not. Refused for that reason; no
# image, and no lock is written anywhere by a normal run.
scn_lock() {
	local ok=0 lock="$T/rt/tools/router/image-packages.lock"
	fake_cache "$2" "$3"
	args_for "$T/out-lock-$RANDOM"
	recipe -- "$1" "${a[@]}"
	[ "$rc" -eq 1 ] && /usr/bin/grep -qF "$LOCK_TEXT (version or package file): dropbear." "$T/run.out" &&
		[ -z "$(images_in "$cur_out" "$T/tmp")" ] && [ -z "$(names_in "$cur_out")" ] && cmp -s "$lock" "$T/out-lock/image-packages.lock" || ok=1
	fake_cache
	return "$ok"
}

case_lock() {
	check lock-replayed-older-list-refused scn_lock "$RECIPE" 0-9 'body of an older dropbear'
	check lock-changed-package-file-refused scn_lock "$RECIPE" 1-1 'another body under the same version'
	check feed-list-other-key scn_keys "$RECIPE"
	check offline-has-no-network scn_offline "$RECIPE"
}

# scn_keys RECIPE: the feed list is signed with a key that lies in IMAGEBUILDER_DIR/keys (the
# cache folder), not in the archive: refused. Only the archive's keys count.
scn_keys() {
	local ok=0
	fake_cache 1-1 'body of dropbear' other
	args_for "$T/out-keys-$RANDOM"
	recipe -- "$1" "${a[@]}"
	[ "$rc" -eq 1 ] && /usr/bin/grep -q 'not signed with a key of the ImageBuilder archive' "$T/run.out" && [ -z "$(names_in "$cur_out")" ] || ok=1
	fake_cache
	return "$ok"
}

# scn_offline RECIPE: with --offline the make sees no network device but the loopback of its own
# namespace; without it, it sees this PC's.
scn_offline() {
	args_for "$T/out-offline-$RANDOM"
	recipe -- "$1" "${a[@]}" --offline
	[ "$rc" -eq 0 ] && [ "$(cat "$T/make.net")" = lo ] || return 1
	run_std "$T/out-online-$RANDOM"
	[ "$rc" -eq 0 ] && [ "$(cat "$T/make.net")" != lo ]
}

# scn_login RECIPE: an image whose dropbear does not take the key (the login test fails) is refused.
scn_login() {
	args_for "$T/out-login-$RANDOM"
	recipe FAKE_LOGIN=fail -- "$1" "${a[@]}"
	[ "$rc" -eq 1 ] && /usr/bin/grep -q 'the login test failed: this image would lock its owner out' "$T/run.out" &&
		[ -z "$(names_in "$cur_out")" ] && ! staging_left
}

case_login() {
	check login-test-failure-refused scn_login "$RECIPE"
	args_for "$T/out-login-id"
	recipe -- "$RECIPE" "${a[@]}" --login-identity "$T/keys/priv"
	[ "$rc" -eq 0 ] && [ "$(tr '\n' ' ' <"$T/make.login" | cut -d' ' -f5,6)" = "--identity $T/keys/priv" ] && pass login-identity-passed-on ||
		fail login-identity-passed-on "rc $rc, the login test got: $(tr '\n' ' ' <"$T/make.login")"
	rm -f -- "$T/make.login"
	args_for "$T/out-login-off"
	recipe -- "$RECIPE" "${a[@]}" --no-login-test
	[ "$rc" -eq 0 ] && [ ! -e "$T/make.login" ] && pass no-login-test-runs-no-test || fail no-login-test-runs-no-test "rc $rc: $(head -c 300 "$T/run.out")"
	recipe -- "$RECIPE" "${a[@]}" --no-login-test --login-identity "$T/keys/priv"
	[ "$rc" -eq 2 ] && pass login-options-exclude || fail login-options-exclude "rc $rc"
}

# public_args OUT: the standard arguments without --ssh-key, with --public-login, in the array a.
public_args() {
	mapfile -t a < <(std_args "$1" | head -n -2)
	a+=(--public-login)
	cur_out=$1
}

# public_files_bad DIR: what the staged files of a --public-login run hold wrongly, or nothing:
# no key, root's empty password of stock 22.03.7, password login on, the public failsafe text, the
# marker the guard reads, and the paths of staged-root.want with the key file left and the marker
public_files_bad() {
	local s=$1 bad='' want
	[ ! -e "$s/etc/dropbear/authorized_keys" ] && [ "$(stat -c %a "$s/etc/dropbear")" = 700 ] || bad+=' key'
	[ "$(head -n 1 "$s/etc/shadow")" = 'root:::0:99999:7:::' ] && [ "$(stat -c %a "$s/etc/shadow")" = 600 ] || bad+=' shadow'
	/usr/bin/grep -qx "	option PasswordAuth 'on'" "$s/etc/config/dropbear" &&
		/usr/bin/grep -qx "	option RootPasswordAuth 'on'" "$s/etc/config/dropbear" &&
		! /usr/bin/grep -q "'off'" "$s/etc/config/dropbear" &&
		/usr/bin/grep -qx "	option BannerFile '/etc/banner.ssh'" "$s/etc/config/dropbear" || bad+=' dropbear'
	[ "$(cat "$s/etc/nmb/login-mode")" = public ] && [ "$(stat -c %a "$s/etc/nmb/login-mode")" = 644 ] || bad+=' marker'
	/usr/bin/grep -q 'no password is asked' "$s/etc/banner.failsafe" &&
		/usr/bin/grep -qF '0.0.0~20261119083000.g6c21c6fc4bc7' "$s/etc/banner.failsafe" &&
		! /usr/bin/grep -q 'key built into' "$s/etc/banner.failsafe" || bad+=' failsafe-text'
	want=$(/usr/bin/grep -vx 'etc/dropbear/authorized_keys f' "$HERE/staged-root.want"; echo 'etc/nmb/login-mode f')
	bad+=$(staged_root_bad "$s" "$want")
	printf '%s' "$bad"
}

# case_public: --public-login builds the stock-like login (owner decision 2026-12-08); the set says
# "skipped (public)", no login test and no WARNING; it excludes --ssh-key and --login-identity; a
# built root that holds an authorized_keys is refused.
case_public() {
	local bad
	rm -f -- "$T/make.login"
	public_args "$T/out-public"
	recipe -- "$RECIPE" "${a[@]}"
	bad=$(public_files_bad "$T/seen")
	[ "$rc" -eq 0 ] && [ -z "$bad" ] && pass public-login-files || fail public-login-files "rc $rc:$bad $(head -c 300 "$T/run.out")"
	login_line "$T/out-public" 'skipped (public)' && [ ! -e "$T/make.login" ] && ! /usr/bin/grep -q WARNING "$T/run.out" &&
		/usr/bin/grep -qF '(public: no key' "$T/run.out" &&
		pass public-login-no-test || fail public-login-no-test "rc $rc: $(tail -n 2 "$T/run.out")"
	public_args "$T/out-public-key"
	recipe -- "$RECIPE" "${a[@]}" --ssh-key "$T/keys/ssh.pub"
	[ "$rc" -eq 2 ] && pass public-login-excludes-ssh-key || fail public-login-excludes-ssh-key "rc $rc"
	recipe -- "$RECIPE" "${a[@]}" --login-identity "$T/keys/priv"
	[ "$rc" -eq 2 ] && pass public-login-excludes-identity || fail public-login-excludes-identity "rc $rc"
	public_args "$T/out-public-rootkey"
	refused_with public-root-holds-a-key 'public image holds an authorized_keys' recipe FAKE_MAKE=root-key -- "$RECIPE" "${a[@]}"
}

# holder DIR: a live process that holds the lock on the folder, as a running recipe would; hpid.
# Returns when the lock is held (the holder says so), not after a guessed time.
holder() {
	rm -f -- "$T/make.held"
	bash -c 'exec 7<"$1"; flock -n 7 && : >"$2"; exec sleep 60' _ "$1" "$T/make.held" &
	hpid=$!
	until [ -e "$T/make.held" ]; do sleep 0.1; done
}

# wait_make_sleeping: the fake make (or cp, mv) of this start wrote its pid and sleeps.
wait_make_sleeping() {
	local n=0
	until [ -s "$T/make.pid" ]; do
		sleep 0.2
		n=$((n + 1))
		[ "$n" -lt 300 ] && kill -0 "$rpid" 2>/dev/null || return 1
	done
}

start_sleeping_run() {
	rm -f -- "$T/make.pid"
	args_for "$1"
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" HOME="$T/home" NMB_IPKTOOL="$T/bin/ipktool" FAKE_MAKE=sleep \
		"$RECIPE" "${a[@]}" >"$T/run.out" 2>&1 &
	rpid=$!
	wait_make_sleeping
}

case_signals() {
	# SIGTERM: bash runs the trap when the make it waits for has ended; the fake make is stopped
	# by the pid it wrote
	start_sleeping_run "$T/out-sig" || { fail staging-removed-sigterm 'the fake make did not start'; return; }
	term_held
	staging_left && fail staging-removed-sigterm 'staging left after SIGTERM' || pass staging-removed-sigterm
	# SIGKILL: no trap runs; the staging folder with the key stays while the make of that run
	# lives (it holds the lock on the folder), and the first run after it removes the folder
	start_sleeping_run "$T/out-kill" || { fail stale-staging-sigkill 'the fake make did not start'; return; }
	kill -KILL "$rpid"
	wait "$rpid" 2>/dev/null || true
	run_std "$T/out-stale1"
	if [ "$rc" -eq 0 ] && staging_left && ! no_body "$T/tmp"; then pass stale-staging-held-is-kept; else fail stale-staging-held-is-kept "rc $rc, or the folder of a live make was removed"; fi
	kill -KILL "$(cat "$T/make.pid")"
	while kill -0 "$(cat "$T/make.pid")" 2>/dev/null; do sleep 0.2; done
	run_std "$T/out-stale2"
	if [ "$rc" -eq 0 ] && ! staging_left && no_body "$T/tmp"; then pass stale-staging-sigkill; else fail stale-staging-sigkill "rc $rc, or the killed run's staging survived the next run"; fi
}

# stage_dir NAME [MARKER-TEXT]: a folder in TMPDIR as a run would have left it.
stage_dir() {
	mkdir -p -- "$T/tmp/$1/files"
	echo 'staged' >"$T/tmp/$1/files/x"
	[ "$#" -lt 2 ] || printf '%s\n' "$2" >"$T/tmp/$1/$MARKER"
}

# scn_stale RECIPE: by lock, not by age, and only what the recipe made. Removed: a folder with the
# marker that nobody holds. Kept: one a live process holds (though it is two days old and has no
# file named lock), one without the marker, one with another marker text, one whose name mktemp
# cannot have given, and a link to a folder that has it all (the link and its target stay).
scn_stale() {
	local left ok=0
	stage_dir nmb-ib-stage.FREEfree "$MARKER_TEXT"
	stage_dir nmb-ib-stage.HELDheld "$MARKER_TEXT"
	stage_dir nmb-ib-stage.NOMARKER
	stage_dir nmb-ib-stage.OTHERTXT 'something else'
	stage_dir nmb-ib-stage.short "$MARKER_TEXT"
	stage_dir elsewhere "$MARKER_TEXT"
	ln -s -- "$T/tmp/elsewhere" "$T/tmp/nmb-ib-stage.LINKlink"
	touch -d '2 days ago' -- "$T/tmp/nmb-ib-stage.HELDheld"
	holder "$T/tmp/nmb-ib-stage.HELDheld"
	args_for "$T/out-stale-$RANDOM"
	recipe -- "$1" "${a[@]}"
	left=$(names_in "$T/tmp")
	[ "$rc" -eq 0 ] && [ "$left" = 'elsewhere nmb-ib-stage.HELDheld nmb-ib-stage.LINKlink nmb-ib-stage.NOMARKER nmb-ib-stage.OTHERTXT nmb-ib-stage.short' ] &&
		[ -f "$T/tmp/elsewhere/files/x" ] && [ -L "$T/tmp/nmb-ib-stage.LINKlink" ] || ok=1
	[ "$ok" -eq 0 ] || printf 'left in TMPDIR: %s\n' "$left" >>"$T/run.out"
	kill -KILL "$hpid"
	wait "$hpid" 2>/dev/null || true
	args_for "$T/out-stale-$RANDOM"
	recipe -- "$1" "${a[@]}"
	[ ! -e "$T/tmp/nmb-ib-stage.HELDheld" ] || ok=1
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	return "$ok"
}

# scn_stale_owner RECIPE: a folder with the right name and marker that belongs to another user is
# left alone. Run as root of a user namespace with a range of ids (the folder gets uid 372
# there), where the recipe could remove it; the folder is removed inside the namespace afterwards.
scn_stale_owner() {
	args_for "$T/out-owner-$RANDOM"
	stage_dir nmb-ib-stage.OTHERusr "$MARKER_TEXT"
	# shellcheck disable=SC2016 # expanded by the inner shell
	recipe -- unshare --map-auto --map-root-user bash -c 'd=$1 kept=$2; shift 2; chown -R 372:372 "$d" || exit 97
		rc=0; "$@" || rc=$?; [ ! -f "$d/files/x" ] || echo kept >"$kept"; rm -rf -- "$d"; exit "$rc"' \
		_ "$T/tmp/nmb-ib-stage.OTHERusr" "$T/make.kept" "$1" "${a[@]}"
	[ "$rc" -eq 0 ] && [ "$(cat "$T/make.kept" 2>/dev/null)" = kept ] || { rm -f -- "$T/make.kept"; return 1; }
	rm -f -- "$T/make.kept"
}

case_stale() {
	check stale-staging-only-the-recipes-own scn_stale "$RECIPE"
	check stale-staging-other-user-kept scn_stale_owner "$RECIPE"
}

# plant NAME FILE SEDEXPR: a copy of the recipe's tree with one rule of FILE changed (it must
# still parse); prints the path of its imagebuilder.sh.
plant() {
	local d="$T/plant-$1/tools/router"
	mkdir -p -- "$d"
	cp -a -- "$T/rt/tools/router/." "$d/"
	sed "$3" "$T/rt/tools/router/$2" >"$d/$2"
	cmp -s "$T/rt/tools/router/$2" "$d/$2" && { echo "plant $1 changed nothing"; return 1; }
	bash -n "$d/$2" || { echo "plant $1 is no shell script any more"; return 1; }
	printf '%s\n' "$d/imagebuilder.sh"
}

# planted NAME FILE SEDEXPR SEEN [ENV=VALUE]: runs the planted recipe (fake make fault ENV) into
# $T/out-p-NAME; the plant is caught when the condition SEEN (a function) holds afterwards.
planted() {
	local name=$1 p
	p=$(plant "$name" "$2" "$3") || { fail "plant-$name" 'the plant changed nothing or does not parse'; return; }
	args_for "$T/out-p-$name"
	snapshot "$T/snap.before" "$cur_out"
	recipe ${5:+"$5"} -- "$p" "${a[@]}"
	snapshot "$T/snap.after" "$cur_out"
	"$4" && pass "plant-$name-caught" || fail "plant-$name" "the case did not see the plant (rc $rc)"
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

# planted_scn NAME FILE SEDEXPR SCENARIO [ARG...]: the scenario must fail with the planted recipe.
planted_scn() {
	local name=$1 p
	p=$(plant "$name" "$2" "$3") || { fail "plant-$name" 'the plant changed nothing or does not parse'; return; }
	shift 3
	local scn=$1
	shift
	if "$scn" "$p" "$@"; then fail "plant-$name" "$scn did not see the plant"; else pass "plant-$name-caught"; fi
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

seen_key_printed() { ! no_body "$T/run.out"; }
seen_accepted() { [ "$rc" -eq 0 ]; }
seen_image_in_out() { [ -n "$(images_in "$cur_out")" ]; }
seen_packages_left() { [ "$(cat "$T/packages.seen")" != "${ipk##*/} f" ]; }
seen_swapped_built() { [ "$rc" -eq 0 ] && [ "$(cat "$T/make.ipksum")" != "$(sha256sum <"$T/ipk.keep" | cut -d' ' -f1)" ]; }
seen_stray() { [ -n "$(stray)" ]; }
seen_preinit() { [ "$rc" -eq 0 ] && [ -e "$T/seen/lib/preinit/99_nmb" ] && [ -n "$(staged_root_bad "$T/seen")" ]; }

# case_plants: each planted recipe drops one rule; the case that guards the rule must see it.
# shellcheck disable=SC2016 # the sed texts are recipe lines
case_plants() {
	local main=imagebuilder.sh out=imagebuilder-out.sh
	# the recipe never holds the key in a shell variable, so a trace cannot show it; the plant
	# prints the staged file instead, which key-not-in-log must see
	planted print-key $main '/^\tprintf .ssh key: /a\	cat -- "$f/etc/dropbear/authorized_keys"' seen_key_printed
	# U-R31: failsafe runs from the image's own files; a file under lib/preinit is outside the allow list
	planted preinit-file $main 's|^\tmkdir -m 0755 -- "\$f/mnt" "\$f/mnt/nmb-data"$|\tmkdir -p -- "$f/lib/preinit" \&\& : >"$f/lib/preinit/99_nmb"\n&|' seen_preinit
	planted trap $out 's/^\ttrap cleanup EXIT$/\t:/' staging_left
	# RT-1043b2a: without the memory rule the package with the 33 MB writable segment is built from
	use_ipk fault
	planted no-memsize $main '/"\$IPKTOOL" memsize /d' seen_accepted
	use_ipk plain
	planted no-imagesize $main '/"\$IPKTOOL" imagesize /d' seen_accepted FAKE_MAKE=big
	planted no-dropbear-check $main '/grep -a -cxF -e "\$keytype"/,+1d' seen_accepted FAKE_MAKE=no-ed25519
	# three rules stop a version no signed list names (the name-and-version set, the cache hash
	# count, the lock): the plant drops all three
	planted no-signed-set-check $main 's/^\t\[ -z "\$extra" \] || die .*/\t:/;/has no entry with a file and SHA-256/d;s/^\tcheck_lock$/\t:/' seen_accepted FAKE_MAKE=dropbear-high
	planted images-straight-to-out $main 's|BIN_DIR="\$stage/out")$|BIN_DIR="$out")|' seen_image_in_out FAKE_MAKE=big
	planted packages-not-emptied $main '/^\tfind "\$copy\/packages" "\$copy\/dl" -mindepth 1 -delete$/d' seen_packages_left
	planted packages-top-level-only $main 's|^\tfind "\$copy/packages" "\$copy/dl" -mindepth 1 -delete$|\tfind "$copy/packages" -maxdepth 1 -type f -delete|' seen_packages_left
	# builds from IPK_DIR again instead of the checked copy, and does not hash what it copied
	planted unchecked-copy $main 's|^\tcp -- "\$ipk" "\$copy/packages/"$|\tcp -- "$ipkdir"/nmbd_*.ipk "$copy/packages/"|;/the copied nmbd package differs from the verified one/d' seen_swapped_built FAKE_SWAP="$ipk"
	cp -- "$T/ipk.keep" "$ipk"
	planted write-outside-out $main '/^\tprintf .ssh key: /a\	cp -- "$stage/body" "$HOME/.nmb-ib-last"' seen_stray
	(cd -- "$T/home" && rm -f -- .nmb-ib-last)
	# the plants of the re-check round of 2026-11-20
	planted_scn keys-from-cache-folder $main 's|^\tmkdir -p -- "\$copy/packages" "\$copy/dl"$|&\n\tcp -- "$ib"/keys/* "$stage/keys/"|' scn_keys
	planted_scn offline-ignored $main '/^\t\[ "\$offline" -eq 0 \] || cmd=(unshare -rn "\${cmd\[@\]}")$/d' scn_offline
	planted_scn cache-any-file-type $main 's|find "\$ib/dl" -maxdepth 1 -type f |find "$ib/dl" -maxdepth 1 |' scn_cache_types
	planted_scn stale-link-followed $out '/^\t\[ ! -L "\$1" \] || return 1$/d' scn_stale
	planted_scn stale-no-marker-rule $out '/^\t\[ -f "\$1\/\$STAGE_MARKER" \] && \[ ! -L "\$1\/\$STAGE_MARKER" \] || return 1$/d;s/^\t\[ "\$(cat -- "\$1\/\$STAGE_MARKER")" = "\$STAGE_MARKER_TEXT" \]$/\t:/' scn_stale
	planted_scn stale-lock-ignored $out '/^\tflock -n 7 || exit 1$/d' scn_stale
	planted_scn stale-any-name $out '/^\t\[\[ "\${1##\*\/}" =~ \$STAGE_NAME_RE \]\] || return 1$/d' scn_stale
	planted_scn stale-any-owner $out '/^\t\[ "\$(stat -c %u -- "\$1")" = "\$(id -u)" \] || return 1$/d' scn_stale_owner
	planted_scn no-lock-check $main 's/^\tcheck_lock$/\t:/' scn_lock 0-9 'body of an older dropbear'
	planted_scn no-login-test $main 's/^\tlogin_check$/\t:/' scn_login
	planted_scn out-content-not-checked $out '/^\tflock -n 9 || die /{n;d}' scn_out_refused
	planted_scn old-set-not-removed $out '/^\tfor f in \${old_set\[@\]:+"\$SET_DONE"} "\${old_set\[@\]}"; do rm -f -- "\$out\/\$f"; done$/d' scn_older_set
	planted_scn publish-straight-into-out $out 's|^\tincoming="\$out/.incoming.\$\$"$|\tincoming="$out"|;/^\tmkdir -m 0700 -- "\$incoming" /d;/^\trmdir -- "\$incoming"$/d;/^\t\[ -z "\$incoming" \] || rm -rf -- "\$incoming"$/d' scn_full_disk
	planted_scn incoming-left-on-signal $out '/^\t\[ -z "\$incoming" \] || rm -rf -- "\$incoming"$/d' scn_term_copy
	planted_scn half-set-left-on-signal $out 's/^\t\tfor f in "\${published\[@\]}"; do rm -f -- "\$out\/\$f"; done$/\t\t:/' scn_term_rename
}
