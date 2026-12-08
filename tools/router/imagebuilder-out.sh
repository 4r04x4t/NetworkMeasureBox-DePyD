#!/usr/bin/env bash
# shellcheck disable=SC2154 # sourced: the variables named at the end of this header are the recipe's
# Part of tools/router/imagebuilder.sh (sourced by it): the staging folder of a run, the removal
# of staging folders that killed runs left, and the one way anything reaches --out.
#
# --out holds nothing, or exactly one complete image set of an earlier run (the files its
# SHA256SUMS lists, SHA256SUMS, and COMPLETE, which is written last and removed first), beside
# at most the build-failed.log of a failed run. Anything else is refused at the start: the
# recipe never mixes its files with files it does not know. The folder is locked (flock on the
# folder itself, so no lock file lies in it) from the start of a run to its end: a second run
# into the same folder ends with exit 2 before it builds. A new set is copied into
# --out/.incoming.<pid>/, synced, compared in size and SHA-256 with the staging folder, and only
# then is the old set removed as a whole and each new file renamed into place, COMPLETE last. A
# set without COMPLETE is not a set, and COMPLETE never stands over a missing or differing file.
# On a failure or signal: before the old set is touched nothing in --out changes; once its
# removal has begun the run removes the rest of it and what it renamed (COMPLETE first), so the
# folder ends empty; once the new COMPLETE is in place the set is finished and stays.
# Uses the recipe's die, inside, TREE, ib, out, stage, man, PROFILE, login_result, public.
set -euo pipefail

readonly STAGE_PATTERN=nmb-ib-stage
readonly STAGE_NAME_RE='^nmb-ib-stage\.[A-Za-z0-9]{8}$'
readonly STAGE_MARKER=.nmb-image-recipe-staging
readonly STAGE_MARKER_TEXT='staging folder of the NMB image recipe (tools/router/imagebuilder.sh)'
readonly STAGE_LOCK_WAIT=30
readonly SET_NAME_RE='^[0-9a-f]{64}  [A-Za-z0-9._~+-]{1,200}$'
readonly SET_DONE=COMPLETE
readonly SET_SUMS=SHA256SUMS
readonly SET_LOGIN=LOGIN-TEST
readonly FAILED_LOG=build-failed.log

stage='' incoming='' old_going=0
published=()
old_set=()

# set_finished: the last rename has happened: the COMPLETE in --out is the new set's.
set_finished() { [ -n "$stage" ] && [ -f "$stage/$SET_DONE" ] && cmp -s -- "$stage/$SET_DONE" "$out/$SET_DONE"; }

# cleanup: the staging folder, and whatever of an unfinished set this run put into --out: its
# COMPLETE first, then the files it renamed, and the rest of an old set whose removal had begun
# (out_content had found exactly these names, under the lock). A finished set is left alone.
cleanup() {
	local f
	if [ "${#published[@]}" -gt 0 ] && ! set_finished; then
		case " ${published[*]} " in *" $SET_DONE "*) rm -f -- "$out/$SET_DONE" ;; esac
		for f in "${published[@]}"; do rm -f -- "$out/$f"; done
	fi
	if [ "$old_going" -eq 1 ] && ! set_finished; then
		for f in "${old_set[@]}"; do rm -f -- "$out/$f"; done
	fi
	[ -z "$incoming" ] || rm -rf -- "$incoming"
	# decided once: a second pass (the EXIT trap after a signal) has no staged COMPLETE to compare
	published=() old_going=0 incoming=''
	if [ -n "$stage" ] && [ -d "$stage" ]; then
		chmod -R u+w -- "$stage" 2>/dev/null || true
		rm -rf -- "$stage"
	fi
}
on_signal() {
	cleanup
	exit "$1"
}

# out_content: sets old_set to the files of the complete set --out holds (none when it is empty);
# dies when --out holds anything else.
out_content() {
	local -a names want
	local sum
	old_set=()
	mapfile -t names < <(find "$out" -mindepth 1 -maxdepth 1 ! -name "$FAILED_LOG" -printf '%f\n' | LC_ALL=C sort)
	[ "${#names[@]}" -gt 0 ] || return 0
	if [ ! -f "$out/$SET_DONE" ] || [ ! -f "$out/$SET_SUMS" ] || [ -n "$(find "$out" -mindepth 1 -maxdepth 1 ! -type f)" ]; then
		die "--out $out holds files that are not one complete image set of an earlier run: give an empty folder" 2
	fi
	sum=$(sha256_of "$out/$SET_SUMS")
	if [ "$(cat -- "$out/$SET_DONE")" != "nmb image set complete, sha256sums $sum" ] || grep -qvE -- "$SET_NAME_RE" "$out/$SET_SUMS"; then
		die "--out $out holds a set whose $SET_DONE or $SET_SUMS is not the recipe's: give an empty folder" 2
	fi
	mapfile -t want < <({ cut -c67- -- "$out/$SET_SUMS"; printf '%s\n' "$SET_DONE" "$SET_SUMS"; } | LC_ALL=C sort)
	[ "${names[*]}" = "${want[*]}" ] || die "--out $out holds other files than its $SET_SUMS lists: give an empty folder" 2
	old_set=("${names[@]}")
}

# out_folder (K1c): outside the worktree and the cache folder, created 0700 or already 0700 and
# ours, and holding nothing the recipe does not know.
out_folder() {
	if inside "$out" "$TREE" || inside "$out" "$ib"; then
		die "--out must lie outside the worktree and the ImageBuilder" 2
	fi
	[ -e "$out" ] || mkdir -m 0700 -- "$out" || die "cannot create --out $out" 2
	if [ ! -d "$out" ] || [ -L "$out" ] || [ "$(stat -c '%a %u' -- "$out")" != "700 $(id -u)" ]; then
		die "--out $out must be a folder of this user with mode 0700" 2
	fi
	out=$(realpath -- "$out")
	exec 9<"$out"
	command -v flock >/dev/null || die 'flock is needed on the PC' 2
	flock -n 9 || die "--out $out is in use by another run of the recipe (a dropbear or an ipktool agent that a killed run left behind can hold the lock too: end it, then run again)" 2
	out_content
}

# own_stage DIR: a staging folder this recipe made, each rule on its own line: the name mktemp
# gave, a real folder and no link, of this user, with the marker file written at its creation.
own_stage() {
	[[ "${1##*/}" =~ $STAGE_NAME_RE ]] || return 1
	[ ! -L "$1" ] || return 1
	[ -d "$1" ] || return 1
	[ "$(stat -c %u -- "$1")" = "$(id -u)" ] || return 1
	[ -f "$1/$STAGE_MARKER" ] && [ ! -L "$1/$STAGE_MARKER" ] || return 1
	[ "$(cat -- "$1/$STAGE_MARKER")" = "$STAGE_MARKER_TEXT" ]
}

# remove_if_free DIR: removes a staging folder of this recipe unless a live process holds it. A
# run locks the folder itself (not a file inside, which could be unlinked while held) from its
# start to its end, and so does every process it started. Exit 0 removed, 1 held, 2 not ours.
remove_if_free() (
	own_stage "$1" || exit 2
	exec 7<"$1" || exit 2
	flock -n 7 || exit 1
	# what is locked is what is checked and removed: the name could have gone to another folder
	[ "$1" -ef /proc/self/fd/7 ] || exit 2
	own_stage "$1" || exit 2
	chmod -R u+w -- "$1" 2>/dev/null || true
	rm -rf -- "$1"
)

# stale_staging (K1): staging folders that a SIGKILL left behind. Not by age: every folder of
# this recipe that no live process holds is removed, so a key body staged by a killed run never
# outlives the next run. A folder without the marker is never removed, whatever its name.
stale_staging() {
	local d rc
	while IFS= read -r -d '' d; do
		rc=0
		remove_if_free "$d" || rc=$?
		case "$rc" in
		0) printf 'removed a stale staging folder: %s\n' "$d" ;;
		1) printf 'left a staging folder that a running process holds: %s\n' "$d" ;;
		*) printf 'left alone, not a staging folder this recipe made (no marker, a link, or another owner): %s\n' "$d" ;;
		esac
	done < <(find "${TMPDIR:-/tmp}" -maxdepth 1 -name "$STAGE_PATTERN.*" -print0)
}

# make_stage: the folder, its lock (on the folder itself), then the marker; nothing else is put
# into a folder before it carries the marker.
make_stage() {
	stage=$(mktemp -d "${TMPDIR:-/tmp}/$STAGE_PATTERN.XXXXXXXX")
	trap cleanup EXIT
	trap 'on_signal 130' INT
	trap 'on_signal 143' TERM
	trap 'on_signal 129' HUP
	! inside "$stage" "$TREE" || die "the staging folder $stage lies inside the worktree"
	chmod 0700 -- "$stage"
	exec 8<"$stage"
	flock -w "$STAGE_LOCK_WAIT" 8 || die "cannot lock the staging folder $stage"
	printf '%s\n' "$STAGE_MARKER_TEXT" >"$stage/$STAGE_MARKER"
}

# publish: only now, after every check, the images, the manifest and the scanned log reach --out.
publish() {
	local f
	local -a names
	cp -- "$stage/build.log" "$stage/out/build.log"
	# what the login test showed for these images, in a file of the set that SHA256SUMS covers
	printf '%s: %s\n' "$SET_LOGIN" "$login_result" >"$stage/out/$SET_LOGIN"
	mapfile -t names < <(cd -- "$stage/out" && printf '%s\n' *"$PROFILE"*-squashfs-sysupgrade.bin *"$PROFILE"*-squashfs-factory.bin "${man##*/}" build.log "$SET_LOGIN")
	(cd -- "$stage/out" && sha256sum -- "${names[@]}") >"$stage/$SET_SUMS"
	! grep -qvE -- "$SET_NAME_RE" "$stage/$SET_SUMS" || die 'an image file has an unexpected name'
	printf 'nmb image set complete, sha256sums %s\n' "$(sha256_of "$stage/$SET_SUMS")" >"$stage/$SET_DONE"
	out_content
	incoming="$out/.incoming.$$"
	mkdir -m 0700 -- "$incoming" || die "cannot write into --out $out"
	for f in "${names[@]}"; do
		cp -- "$stage/out/$f" "$incoming/$f" || die "cannot copy $f into --out (is the disk full?)"
		[ "$(stat -c %s -- "$incoming/$f")" = "$(stat -c %s -- "$stage/out/$f")" ] || die "$f in --out has another size than the checked file"
	done
	cp -- "$stage/$SET_SUMS" "$stage/$SET_DONE" "$incoming/" || die "cannot write into --out (is the disk full?)"
	sync -- "$incoming"/* "$incoming" || die 'cannot sync the files in --out'
	(cd -- "$incoming" && sha256sum --check --quiet --strict -- "$SET_SUMS" >/dev/null 2>&1) || die 'a file in --out differs from the checked one'
	cmp -s -- "$stage/$SET_DONE" "$incoming/$SET_DONE" || die "$SET_DONE in --out differs"
	# the old set goes as a whole, its COMPLETE first; then the new files, COMPLETE last
	old_going=1
	for f in ${old_set[@]:+"$SET_DONE"} "${old_set[@]}"; do rm -f -- "$out/$f"; done
	for f in "${names[@]}" "$SET_SUMS" "$SET_DONE"; do
		published+=("$f")
		mv -T -- "$incoming/$f" "$out/$f"
	done
	rmdir -- "$incoming"
	sync -- "$out"
	incoming=''
	published=()
	old_going=0
	rm -f -- "$out/$FAILED_LOG"
	if [ "$public" -eq 1 ]; then
		printf 'images in %s (public: no key, root without a password until set); the set is listed in %s\n' "$out" "$SET_SUMS"
	else
		printf 'images in %s (they hold the ssh key: delete them after flashing); the set is listed in %s\n' "$out" "$SET_SUMS"
	fi
}
