#!/usr/bin/env bash
# router:probes of tools/router/build.sh (package RT-1043b1, B-R03): the test helpers must never
# reach a device. daemonprobe runs the router daemon without sandbox.Require, jailprobe can run
# without the filter; neither may be below tools/router/files or in the .ipk, by file name and
# by content (verifier finding 12: a helper copied in under another name passed the name check).
# The checks are first shown what they must find: a planted name list and the built helpers
# themselves under the name nmbd; and they must find nothing in the built nmbd.
# Usage: tools/router/probes.sh NMBD IPK HELPER... (run from the repository root; each HELPER is
#        a built helper, in the order of PROBES).    Exit: 0 clean, 1 a helper found, 2 usage.
set -euo pipefail

# The test helpers that must never be in a package.
readonly PROBES='jailprobe daemonprobe'
# A text each helper's program holds, whatever the file is called: jailprobe's own output line
# and daemonprobe's marker (tools/router/daemonprobe/main.go, const marker; its test keeps the
# two equal).
readonly -a PROBE_MARKS=('jailprobe: sandbox ' 'daemonprobe: test helper of RT-1043b1, never packaged')
readonly FILES=tools/router/files

[ "$#" -eq 4 ] || { echo 'usage: tools/router/probes.sh NMBD IPK JAILPROBE DAEMONPROBE' >&2; exit 2; }
bin=$1 ipk=$2
shift 2
for f in "$bin" "$ipk" "$@"; do
	[ -f "$f" ] || { echo "probes.sh: $f is not a file (router:build, router:seccomp-trace and router:ipk make them)" >&2; exit 2; }
done
[ -d "$FILES" ] || { echo "probes.sh: no $FILES here; run from the repository root" >&2; exit 2; }
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT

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

fail() {
	echo "$*"
	exit 1
}

printf './usr/sbin/nmbd\n./usr/sbin/daemonprobe\n' >"$d/planted"
probes_listed "$d/planted" >/dev/null || fail 'the name check does not find a planted daemonprobe: it proves nothing'
mkdir -p -- "$d/disguised/usr/sbin" "$d/clean" "$d/ipk"
for helper in "$@"; do
	cp -- "$helper" "$d/disguised/usr/sbin/nmbd"
	found=$(probes_inside "$d/disguised") || fail "the content check does not find $helper under the name nmbd: it proves nothing"
	# each helper holds its own text and not the other's
	[ "$(wc -l <<<"$found")" -eq 1 ] || fail "$helper holds more than one helper's text: $found"
done
cp -- "$bin" "$d/clean/nmbd"
if probes_inside "$d/clean"; then fail 'the built nmbd holds the text of a test helper'; fi
(cd -- "$FILES" && find . -mindepth 1) >"$d/files"
if probes_listed "$d/files"; then fail "a test helper is below $FILES"; fi
if probes_inside "$FILES"; then fail "a file below $FILES is a test helper"; fi
# an .ipk is a gzip tar of debian-binary, control.tar.gz and data.tar.gz
tar -xzOf "$ipk" ./data.tar.gz >"$d/data.tar.gz"
tar -tzf "$d/data.tar.gz" >"$d/list"
grep -qx './usr/sbin/nmbd' "$d/list" || fail "the file list of the .ipk does not name nmbd (the check proves nothing): $(tr '\n' ' ' <"$d/list")"
if probes_listed "$d/list"; then fail 'a test helper is in the .ipk'; fi
tar -xzf "$d/data.tar.gz" -C "$d/ipk"
cmp -s -- "$bin" "$d/ipk/usr/sbin/nmbd" || fail 'usr/sbin/nmbd of the .ipk is not the built nmbd'
if probes_inside "$d/ipk"; then fail 'a file of the .ipk is a test helper'; fi
printf 'no test helper (%s) by name or by content in %s files of %s or %s files of the .ipk\n' \
	"$PROBES" "$(wc -l <"$d/files")" "$FILES" "$(wc -l <"$d/list")"
