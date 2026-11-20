#!/usr/bin/env bash
# router:probes of tools/router/build.sh (package RT-1043b1, B-R03): only the reviewed files
# reach a device, and never a test helper. daemonprobe runs the router daemon without the
# proof of the seccomp filter, jailprobe can run without the filter.
#
# 1. The guard (second check, finding 6): tools/router/files and the .ipk's data archive hold
#    exactly the paths of tools/router/package-files.txt, each of its type and mode, owned by
#    0/0 in the archive. A link, a device, a new file, another mode: refused. The files below
#    tools/router/files are text of at most MAX_TEXT bytes (no program fits a text file with
#    no NUL byte), the same files are in the .ipk byte for byte, and usr/sbin/nmbd of the .ipk
#    is the built nmbd.
# 2. A second line of defence: no file holds a helper's name or its text (verifier finding 12:
#    a helper copied in under another name passed the name check), and nmbd does not hold the
#    function only the helper's build tag links (routerd.RunUnfiltered). A text match cannot
#    find a transformed copy (compressed, or with one byte of the text changed): that is what
#    the list of 1 is for.
# Every check is first shown what it must find (planted lists, a planted link, the built
# helpers themselves under the name nmbd) and must find nothing in the real files.
# Usage: tools/router/probes.sh NMBD IPK HELPER... (run from the repository root; each HELPER is
#        a built helper, in the order of PROBES).    Exit: 0 clean, 1 a finding, 2 usage.
set -euo pipefail
export LC_ALL=C

# The test helpers that must never be in a package.
readonly PROBES='jailprobe daemonprobe'
# A text each helper's program holds, whatever the file is called: jailprobe's own output line
# and daemonprobe's marker (tools/router/daemonprobe/main.go, const marker; its test keeps the
# two equal).
readonly -a PROBE_MARKS=('jailprobe: sandbox ' 'daemonprobe: test helper of RT-1043b1, never packaged')
# The function that runs the daemon body without the proof of the filter. Go keeps function
# names in a stripped program; only a build with the tag nmbprobe has this one.
readonly UNFILTERED='nmb/internal/routerd.RunUnfiltered'
readonly FILES=tools/router/files
readonly PACKAGE_LIST=tools/router/package-files.txt
readonly MAX_TEXT=65536

[ "$#" -eq 4 ] || { echo 'usage: tools/router/probes.sh NMBD IPK JAILPROBE DAEMONPROBE' >&2; exit 2; }
for f in "$@"; do
	[ -f "$f" ] || { echo "probes.sh: $f is not a file (router:build, router:seccomp-trace and router:ipk make them)" >&2; exit 2; }
done
# absolute paths: the planted cases work inside other folders
bin=$(realpath -- "$1") ipk=$(realpath -- "$2")
set -- "$(realpath -- "$3")" "$(realpath -- "$4")"
if [ ! -d "$FILES" ] || [ ! -f "$PACKAGE_LIST" ]; then
	echo "probes.sh: no $FILES or $PACKAGE_LIST here; run from the repository root" >&2
	exit 2
fi
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT

fail() {
	echo "$*"
	exit 1
}

# listed_all: the lines of the reviewed list, "mode<TAB>path", sorted.
listed_all() { grep -v '^#' -- "$PACKAGE_LIST" | sort; }

# listed_files: the lines of the list that tools/router/files must hold (all outside ./usr).
listed_files() { listed_all | awk -F '\t' 'index($2, "./usr/") != 1'; }

# tree_entries DIR: every entry below DIR as a line of the list. A folder is "drwxr-xr-x" (its
# mode in a checkout follows the umask and does not reach the package), a regular file is
# rw-r--r-- or, when its owner may run it, rwxr-xr-x (ipktool's rule); a file with a set-id or
# sticky bit, or one others may write, and anything that is no file or folder (a link, a pipe,
# a device) gets a mode no line of the list has.
tree_entries() {
	(cd -- "$1" && find . -mindepth 1 -printf '%y\t%m\t%p\n') | awk -F '\t' '
		$1 == "d" { print "drwxr-xr-x\t" $3 "/"; next }
		$1 == "f" && length($2) <= 3 && $2 !~ /[2367]$/ {
			owner = substr($2, 1, 1)
			print ((owner ~ /[1357]/) ? "-rwxr-xr-x" : "-rw-r--r--") "\t" $3
			next
		}
		{ print "type-" $1 "-mode-" $2 "\t" $3 }' | sort
}

# ipk_entries DATA_TAR_GZ: every entry of the archive as a line of the list. An owner other
# than 0/0 is put into the mode, and tar prints a link as "path -> target": neither equals a
# line of the list.
ipk_entries() {
	tar --numeric-owner -tvzf "$1" | awk '{
		mode = $1
		if ($2 != "0/0") mode = mode "@" $2
		name = $0
		sub(/^([^ ]+ +){5}/, "", name)
		print mode "\t" name
	}' | sort
}

# same_entries WHAT WANT_FILE GOT_FILE: status 0 when the two lists are the same; else the
# difference is printed (< reviewed, > found).
same_entries() {
	cmp -s -- "$2" "$3" && return 0
	printf '%s does not hold exactly the entries of %s (< reviewed, > found):\n' "$1" "$PACKAGE_LIST"
	diff -- "$2" "$3" | grep '^[<>]' || true
	return 1
}

# not_text DIR: prints the regular files below DIR that are not text of at most MAX_TEXT
# bytes; status 0 when there is one.
not_text() {
	local f hit=1
	while IFS= read -r -d '' f; do
		if [ "$(stat -c %s -- "$f")" -gt "$MAX_TEXT" ] || grep -q -a -P '\x00' -- "$f"; then
			printf '%s is not a text file of at most %s bytes\n' "${f#"$1"/}" "$MAX_TEXT"
			hit=0
		fi
	done < <(find "$1" -type f -print0)
	return "$hit"
}

# probes_listed LISTFILE: prints the lines that name a test helper; status 0 when there is one.
probes_listed() {
	local p hit=1
	for p in $PROBES; do
		if grep -F -- "$p" "$1"; then hit=0; fi
	done
	return "$hit"
}

# probes_inside DIR: prints the regular files below DIR that hold a helper's text; status 0
# when there is one. This is the check by content: a helper under another name is found.
probes_inside() {
	local f m hit=1
	while IFS= read -r -d '' f; do
		for m in "${PROBE_MARKS[@]}"; do
			if grep -a -q -F -- "$m" "$f"; then
				printf '%s holds "%s"\n' "${f#"$1"/}" "$m"
				hit=0
			fi
		done
	done < <(find "$1" -type f -print0)
	return "$hit"
}

# --- The checks are shown what they must find. ---
listed_all >"$d/want-ipk"
listed_files >"$d/want-files"
if [ ! -s "$d/want-files" ] || ! grep -qxF -- "-rwxr-xr-x$(printf '\t')./usr/sbin/nmbd" "$d/want-ipk"; then
	fail "$PACKAGE_LIST lists no file, or not ./usr/sbin/nmbd: the list check proves nothing"
fi
mkdir -p -- "$d/plant"
# gzip_to PATH FILE: a compressed copy of FILE at PATH.
gzip_to() { gzip -c -- "$2" >"$1"; }
# listed_tree DIR LISTFILE: makes the folders and (empty) files of a list below DIR, with the
# modes of the list. The planted cases start from this tree, not from the real files, so that
# they show what the check finds whatever the real files are.
listed_tree() {
	local mode path
	rm -rf -- "$1"
	mkdir -p -- "$1"
	while IFS=$'\t' read -r mode path; do
		case "$mode" in
		d*) mkdir -p -- "$1/$path" ;;
		*)
			mkdir -p -- "$1/${path%/*}"
			: >"$1/$path"
			chmod 0644 -- "$1/$path"
			[ "$mode" != -rwxr-xr-x ] || chmod 0755 -- "$1/$path"
			;;
		esac
	done <"$2"
	find "$1" -type d -exec chmod 0755 {} +
}
# planted_tree NAME COMMAND...: the listed package files with COMMAND run inside them must be
# refused by the list check; with the COMMAND true they must pass.
planted_tree() {
	local name=$1
	shift
	listed_tree "$d/plant/tree" "$d/want-files"
	(cd -- "$d/plant/tree" && "$@")
	tree_entries "$d/plant/tree" >"$d/plant/got"
	if [ "$name" = 'nothing' ]; then
		same_entries 'the unchanged tree' "$d/want-files" "$d/plant/got" || fail 'the list check refuses exactly the listed files: it proves nothing'
	elif same_entries planted "$d/want-files" "$d/plant/got" >/dev/null; then
		fail "the list check does not refuse $name below the package files: it proves nothing"
	fi
}
planted_tree 'nothing' true
planted_tree 'a link' ln -s nmbd etc/init.d/nmbd-debug
planted_tree 'a link in the place of a file' ln -sf /bin/sh lib/upgrade/keep.d/nmbd
planted_tree 'a compressed copy of a helper' gzip_to etc/nmbd.gz "$2"
planted_tree 'a file made executable' chmod 0755 etc/capabilities/nmbd.json
planted_tree 'a set-id file' chmod 4755 etc/init.d/nmbd
planted_tree 'a file others may write' chmod 0666 lib/upgrade/keep.d/nmbd
planted_tree 'a pipe' mkfifo etc/pipe
planted_tree 'a missing file' rm lib/upgrade/keep.d/nmbd
# planted_archive NAME OWNER COMMAND...: an archive of the listed package files with COMMAND
# run inside the tree first, packed as OWNER, must be refused by the list check of the .ipk;
# with the COMMAND true and owner 0 it must pass.
planted_archive() {
	local name=$1 owner=$2
	shift 2
	listed_tree "$d/plant/tree" "$d/want-ipk"
	(cd -- "$d/plant/tree" && "$@")
	(cd -- "$d/plant/tree" && find . -mindepth 1 -print0 | sort -z | tar --no-recursion --null -T - --numeric-owner --owner="$owner" --group=0 -czf "$d/plant/data.tar.gz")
	ipk_entries "$d/plant/data.tar.gz" >"$d/plant/got"
	if [ "$name" = 'nothing' ]; then
		same_entries 'the unchanged archive' "$d/want-ipk" "$d/plant/got" || fail 'the list check refuses an archive of exactly the listed files: it proves nothing'
	elif same_entries planted "$d/want-ipk" "$d/plant/got" >/dev/null; then
		fail "the list check does not refuse $name in the archive: it proves nothing"
	fi
}
planted_archive 'nothing' 0 true
planted_archive 'a link' 0 ln -s nmbd usr/sbin/nmbd-debug
planted_archive 'a compressed copy of a helper' 0 gzip_to usr/sbin/nmbd.gz "$2"
planted_archive 'another mode' 0 chmod 0777 usr/sbin/nmbd
planted_archive 'a set-id program' 0 chmod 4755 usr/sbin/nmbd
planted_archive 'another owner' 372 true
mkdir -p -- "$d/plant/text"
cp -- "$bin" "$d/plant/text/nmbd"
not_text "$d/plant/text" >/dev/null || fail 'the text check takes the built nmbd for a text file: it proves nothing'
printf './usr/sbin/nmbd\n./usr/sbin/daemonprobe\n' >"$d/planted"
probes_listed "$d/planted" >/dev/null || fail 'the name check does not find a planted daemonprobe: it proves nothing'
mkdir -p -- "$d/disguised/usr/sbin" "$d/clean" "$d/ipk"
for helper in "$@"; do
	cp -- "$helper" "$d/disguised/usr/sbin/nmbd"
	found=$(probes_inside "$d/disguised") || fail "the content check does not find $helper under the name nmbd: it proves nothing"
	# each helper holds its own text and not the other's
	[ "$(wc -l <<<"$found")" -eq 1 ] || fail "$helper holds more than one helper's text: $found"
done
grep -a -q -F -- "$UNFILTERED" "$2" || fail "the built daemonprobe does not hold $UNFILTERED: the check for it proves nothing"

# --- The real files. ---
tree_entries "$FILES" >"$d/got-files"
same_entries "$FILES" "$d/want-files" "$d/got-files" || exit 1
if not_text "$FILES"; then fail "a file below $FILES is no text file"; fi
cp -- "$bin" "$d/clean/nmbd"
if probes_inside "$d/clean"; then fail 'the built nmbd holds the text of a test helper'; fi
if grep -a -q -F -- "$UNFILTERED" "$bin"; then fail "the built nmbd holds $UNFILTERED: it was built with the tag nmbprobe"; fi
(cd -- "$FILES" && find . -mindepth 1) >"$d/files"
if probes_listed "$d/files"; then fail "a test helper is below $FILES"; fi
if probes_inside "$FILES"; then fail "a file below $FILES is a test helper"; fi
# an .ipk is a gzip tar of debian-binary, control.tar.gz and data.tar.gz
tar -xzOf "$ipk" ./data.tar.gz >"$d/data.tar.gz"
ipk_entries "$d/data.tar.gz" >"$d/got-ipk"
same_entries 'the .ipk' "$d/want-ipk" "$d/got-ipk" || exit 1
tar -tzf "$d/data.tar.gz" >"$d/list"
grep -qx './usr/sbin/nmbd' "$d/list" || fail "the file list of the .ipk does not name nmbd (the check proves nothing): $(tr '\n' ' ' <"$d/list")"
if probes_listed "$d/list"; then fail 'a test helper is in the .ipk'; fi
# Only now, with nothing but listed files and folders in it, is the archive unpacked.
tar -xzf "$d/data.tar.gz" -C "$d/ipk"
cmp -s -- "$bin" "$d/ipk/usr/sbin/nmbd" || fail 'usr/sbin/nmbd of the .ipk is not the built nmbd'
while IFS= read -r -d '' f; do
	cmp -s -- "$f" "$d/ipk/${f#"$FILES"/}" || fail "${f#"$FILES"/} of the .ipk is not the file of $FILES"
done < <(find "$FILES" -type f -print0)
if probes_inside "$d/ipk"; then fail 'a file of the .ipk is a test helper'; fi
printf 'exactly the %s reviewed entries in the .ipk and the %s below %s; no test helper (%s) by name or by content\n' \
	"$(wc -l <"$d/want-ipk")" "$(wc -l <"$d/want-files")" "$FILES" "$PROBES"
