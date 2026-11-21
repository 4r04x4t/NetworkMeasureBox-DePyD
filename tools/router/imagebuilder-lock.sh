#!/usr/bin/env bash
# shellcheck disable=SC2154 # sourced: the variables named at the end of this header are the recipe's
# Part of tools/router/imagebuilder.sh (sourced by it): the pinned package set of the image
# (re-check finding 3). A feed list is signed with the release key, and so is every older list of
# the same release: the signature alone lets a replayed, older list bring an older dropbear into
# the image. tools/router/image-packages.lock therefore names every package of the image with
# its exact version and the SHA-256 of the .ipk it is installed from; the recipe fails when the
# image it built, or a package file it used, differs. The lock changes only by a deliberate
# run with --update-lock, which builds no image set: it writes the new lock into --out for
# review; the owner compares it, copies it over the committed file and commits it.
# Uses the recipe's die, sha256_of, HERE, stage, copy, man, out, ibsum, published, NMB_BASE, PROFILE.
set -euo pipefail

readonly LOCK_NAME=image-packages.lock
readonly LOCK_FILE="$HERE/$LOCK_NAME"
readonly LOCK_ROW_RE='^[A-Za-z0-9._+-]+	[A-Za-z0-9.~+*-]+	([0-9a-f]{64}|[*])$'

# lock_local: before make runs, the packages the archive itself holds (libc, kernel): name,
# version and SHA-256 of each file; nmbd is the row "nmbd * *" (tied to NMB's signature).
lock_local() {
	local f n
	: >"$stage/lock.local"
	while IFS= read -r -d '' f; do
		n=${f##*/}
		[[ "$n" =~ ^([^_]+)_([^_]+)_.+\.ipk$ ]] || die "unexpected package name in the archive: $n"
		printf '%s\t%s\t%s\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "$(sha256_of "$f")" >>"$stage/lock.local"
	done < <(find "$copy" -type f \( -name 'libc_*.ipk' -o -name 'kernel_*.ipk' \) -print0 | LC_ALL=C sort -z)
	awk -F'\t' '{ print $1 " - " $2 }' "$stage/lock.local" >"$stage/allowed.local"
	printf 'nmbd - %s\n' "$version" >>"$stage/allowed.local"
	printf 'nmbd\t*\t*\n' >>"$stage/lock.local"
}

# lock_of_image: name, version and SHA-256 of every package of the built image, from the files
# that were hashed in this run ($stage/feed.rows: the cached .ipk of each installed feed package).
lock_of_image() {
	LC_ALL=C sort -u -- "$stage/feed.rows" "$stage/lock.local" >"$stage/lock.image"
	[ "$(wc -l <"$stage/lock.image")" -eq "$(wc -l <"$man")" ] || die 'the image manifest and the hashed package files do not match one to one'
	! grep -qvE -- "$LOCK_ROW_RE" "$stage/lock.image" || die 'a package name or version has an unexpected form'
}

# check_lock: the image is exactly the committed lock.
check_lock() {
	local diffs
	[ -f "$LOCK_FILE" ] || die "the lock file $LOCK_FILE is missing"
	lock_of_image
	grep -v '^#' -- "$LOCK_FILE" | LC_ALL=C sort >"$stage/lock.want"
	if ! cmp -s -- "$stage/lock.want" "$stage/lock.image"; then
		diffs=$(LC_ALL=C comm -3 -- "$stage/lock.want" "$stage/lock.image" | awk -F'\t' '{ print ($1 == "" ? $2 : $1) }' | LC_ALL=C sort -u | sed -n 1,5p | paste -sd' ' -)
		die "the image differs from the pinned package set $LOCK_NAME (version or package file): $diffs. A replayed or changed feed is refused; a wanted update is made with --update-lock and reviewed"
	fi
	printf 'lock: %s packages, each with the version and the SHA-256 of %s\n' "$(wc -l <"$stage/lock.image")" "$LOCK_NAME"
}

# write_lock (--update-lock): the new lock into --out, with where it came from; no image set.
write_lock() {
	local l
	lock_of_image
	{
		printf '# The pinned package set of the NMB image (tools/router/imagebuilder.sh, imagebuilder-lock.sh).\n'
		printf '# One row per package of the image: name, version, SHA-256 of the .ipk it is installed from.\n'
		printf '# The recipe fails when the image it built or a package file it used differs from a row.\n'
		printf '# nmbd changes with every build and is tied to the signature on its manifest (row "nmbd * *").\n'
		printf '# Written only by imagebuilder.sh --update-lock; compared, reviewed, then committed.\n'
		printf '# Base: %s, profile %s\n' "$NMB_BASE" "$PROFILE"
		printf '# ImageBuilder archive SHA-256: %s\n' "$ibsum"
		for l in "$stage/lists"/*; do
			printf '# feed list %s SHA-256 (unpacked): %s\n' "${l##*/}" "$(sha256_of "$l")"
		done
		cat -- "$stage/lock.image"
	} >"$stage/$LOCK_NAME"
	published+=("$LOCK_NAME")
	cp -- "$stage/$LOCK_NAME" "$out/$LOCK_NAME" || die "cannot write $LOCK_NAME into --out"
	cmp -s -- "$stage/$LOCK_NAME" "$out/$LOCK_NAME" || die "$LOCK_NAME in --out differs"
	published=()
	printf 'new lock: %s/%s (%s packages). No image was written. Compare it with %s, then copy and commit it.\n' \
		"$out" "$LOCK_NAME" "$(wc -l <"$stage/lock.image")" "$LOCK_FILE"
	if [ -f "$LOCK_FILE" ]; then
		grep -v '^#' -- "$LOCK_FILE" | LC_ALL=C sort | LC_ALL=C comm -3 -- - "$stage/lock.image" |
			awk -F'\t' 'NR <= 40 { if ($1 == "") print "new: " $2 " " $3; else print "old: " $1 " " $2 }'
	fi
}
