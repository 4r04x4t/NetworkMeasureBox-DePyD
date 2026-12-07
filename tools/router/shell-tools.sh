#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2016,SC2086 # "a && b || usage"; planted scripts are literal text; SHELL_WORDS is split on purpose
# shell-tools.sh (package RTFIX1): the router's shell scripts call only programs the image has,
# and no procd jail with a mount namespace runs a script.
# Fault 1 (2026-12-07, the flashed RTFINAL image): /etc/init.d/nmb-fetch called "stat -c %u";
# the image's busybox has no stat applet, so the broker never started. The selftests ran the
# broker script, never its init script, so nothing ran the line.
# Fault 2 (same day): "procd_add_jail nmb-fetch-jail procfs requirejail" gave ujail a mount
# namespace. ujail mounts into it the command's ELF file and its libraries only: the command
# was /bin/sh, so /usr/libexec/nmb-fetch was missing there ("can't open", exit 2). The selftest
# ran the script in a chroot that holds every file, never through ujail, and passed.
#   tools  every command word of each shipped shell script (tools/router/image-files and
#          tools/router/files, "#!/bin/sh" first line) is a shell builtin or keyword, a function
#          of the script or of the rootfs's rc.common/procd.sh/functions.sh, or a program in the
#          rootfs's /bin, /sbin, /usr/bin, /usr/sbin, /usr/libexec (busybox applets are links
#          there) or in the image files themselves.
#   jail   an init script whose instance command is an interpreter (/bin/sh, /bin/ash) has no
#          namespace option on its procd_add_jail line.
# Both checks are first shown what they must find: planted scripts with "stat -c %u" and with
# "procd_add_jail x procfs requirejail" must be refused, then the real files must pass.
# Usage: tools/router/shell-tools.sh --rootfs DIR.   Exit: 0 clean, 1 a finding, 2 usage.
set -euo pipefail
export LC_ALL=C

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || {
	echo 'usage: shell-tools.sh --rootfs DIR' >&2
	exit 2
}
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
[ -x "$ROOTFS/bin/busybox" ] && [ -f "$ROOTFS/etc/rc.common" ] || {
	echo "$ROOTFS is not the 22.03.7 rootfs" >&2
	exit 2
}

# Words of ash that are no program: keywords and builtins (busybox ash, 22.03.7).
readonly SHELL_WORDS='if then else elif fi case esac for while until do done in function
. : [ [[ alias bg break cd chdir command continue echo eval exec exit export false fg getopts
hash help history jobs kill let local printf pwd read readonly return set shift source test
times trap true type ulimit umask unalias unset wait'
# ujail's namespace options of procd_add_jail (procd.sh 22.03.7): any of them makes a mount
# namespace.
readonly JAIL_NS='log|ubus|procfs|sysfs|ronly|requirejail-ns'

# Programs that packages the image adds bring (program:package); each package must be an "add"
# row of image-packages.tsv. The base rootfs does not hold them.
readonly IMAGE_PROGRAMS='wg:wireguard-tools fsck.fat:dosfstools uclient-fetch:uclient-fetch'

# image_programs: the programs of IMAGE_PROGRAMS, after their packages are checked.
image_programs() {
	local e
	for e in $IMAGE_PROGRAMS; do
		grep -q "^${e#*:}	add	" -- "$HERE/image-packages.tsv" || {
			echo "shell-tools: ${e#*:} is no added package of image-packages.tsv" >&2
			return 1
		}
		printf '%s\n' "${e%%:*}"
	done
}

# known FILE...: the programs of the rootfs and the image, then every function name the given
# shell files define (the shipped scripts source each other), one per line.
known() {
	local d
	for d in bin sbin usr/bin usr/sbin usr/libexec; do
		[ -d "$ROOTFS/$d" ] && ls -1 -- "$ROOTFS/$d"
	done
	image_programs
	find "$HERE/image-files" "$HERE/files" -type f -printf '%f\n'
	printf '%s\n' $SHELL_WORDS
	# procd.sh makes these functions at run time (_procd_wrapper NAME...)
	sed -n '/^_procd_wrapper \\$/,/^$/s/^[[:space:]]*\(procd_[a-z_]*\).*/\1/p' -- "$ROOTFS/lib/functions/procd.sh"
	sed -n 's/^[[:space:]]*\([A-Za-z_][A-Za-z0-9_]*\)[[:space:]]*()[[:space:]]*{*.*$/\1/p' -- "$@"
}

# commands FILE: the words in command position, one per line (shell-commands.awk).
commands() {
	awk -f "$HERE/shell-commands.awk" -- "$1"
}

# shells DIR...: the shipped files whose first line runs /bin/sh.
shells() {
	local f
	while IFS= read -r -d '' f; do
		head -n1 -- "$f" | grep -Eq '^(#!/bin/sh|# shellcheck shell=sh)' && printf '%s\n' "$f"
	done < <(find "$@" -type f -print0 | sort -z)
}

# check_tools FILE...: prints "FILE: NAME" for every command word that is not known; the
# functions of all shipped scripts count as known.
check_tools() {
	local f libs k
	libs=("$ROOTFS/etc/rc.common" "$ROOTFS/lib/functions/procd.sh" "$ROOTFS/lib/functions.sh")
	k=$(known "${libs[@]}" "${files[@]}" "$@" | sort -u)
	for f in "$@"; do
		commands "$f" | sort -u | comm -23 - <(printf '%s\n' "$k") | sed "s|^|${f#"$HERE/"}: |"
	done
}

# check_jail FILE...: prints "FILE: jail" for an interpreter command run in a jail namespace.
check_jail() {
	local f
	for f in "$@"; do
		grep -Eq "procd_set_param command /bin/(a)?sh " -- "$f" || continue
		! grep -Eq "^[[:space:]]*procd_add_jail [^ ]+ (.* )?($JAIL_NS)( |$)" -- "$f" || printf '%s: jail\n' "${f#"$HERE/"}"
	done
}

mapfile -t files < <(shells "$HERE/image-files" "$HERE/files")
t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
mkdir -p -- "$t/p"
printf '#!/bin/sh /etc/rc.common\nok() { [ "$(stat -c %%u -- /tmp)" = 0 ] && ls -ldn /tmp; }\n' >"$t/p/stat"
printf '#!/bin/sh /etc/rc.common\nstart_service() {\n\tprocd_open_instance\n\tprocd_set_param command /bin/sh /usr/libexec/x serve\n\tprocd_add_jail x procfs requirejail\n\tprocd_close_instance\n}\n' >"$t/p/jail"
[ "$(check_tools "$t/p/stat")" = "$t/p/stat: stat" ] || {
	echo "shell-tools: the planted stat call was not found: $(check_tools "$t/p/stat")"
	exit 1
}
[ "$(check_jail "$t/p/jail")" = "$t/p/jail: jail" ] || {
	echo 'shell-tools: the planted procfs jail was not found'
	exit 1
}

[ "${#files[@]}" -ge 10 ] || {
	echo "shell-tools: only ${#files[@]} shell scripts found"
	exit 1
}
found=$(check_tools "${files[@]}"; check_jail "${files[@]}")
if [ -n "$found" ]; then
	printf '%s\n' "$found"
	echo 'shell-tools: FAILED'
	exit 1
fi
echo "shell-tools: ok (${#files[@]} scripts)"
