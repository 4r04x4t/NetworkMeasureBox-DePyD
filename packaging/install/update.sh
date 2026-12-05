#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Replace the installed nmbd, nmb-netd, the root helpers (nmb-*-apply), the kit binaries and the
# binaries of the parts already installed with the ones in --bin-dir; settings and data stay. When
# nmb-netd (if it ran) or nmbd does not come up within NMB_UPDATE_WAIT_SECS (polled: the unit
# active and nmbd's web listener in the journal since the restart), every replaced file goes back.
# On an image-based system (ostree: Bazzite, Fedora Atomic) the binaries live in /usr/local/bin
# and the kit in /usr/local/lib/nmbd, as install.sh put them.
#
# Usage:  sudo ./update.sh --bin-dir DIR [--dry-run]       Test harness only: --root DIR
# Exit: 0 updated; 1 refused, or the new nmbd did not come up and the old files are back.
set -Eeuo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
# shellcheck source=choose.sh
. "$HERE/choose.sh"

USAGE='usage: update.sh --bin-dir DIR [--dry-run]'
ROOT='' DRY=0 FAKE=0 BINSRC=''
while [ "$#" -gt 0 ]; do
	case "$1" in
	--bin-dir) BINSRC=${2:?$USAGE}; shift 2 ;;
	--dry-run) DRY=1; shift ;;
	--root) ROOT=${2:?$USAGE}; FAKE=1; shift 2 ;;
	*) die "unknown option $1 ($USAGE)" ;;
	esac
done
[ -n "$BINSRC" ] || die "no --bin-dir DIR given ($USAGE)"
BINSRC=$(cd -- "$BINSRC" && pwd) || die "--bin-dir $BINSRC is not a folder"
paths_init
need_root
START_WAIT=${NMB_UPDATE_WAIT_SECS:-30}
case $START_WAIT in '' | *[!0-9]*) die "NMB_UPDATE_WAIT_SECS is not a whole number of seconds" ;; esac
NETD_UNIT=nmb-netd.service
OLD_SUFFIX=.previous

[ -e "$ROOT$BINDIR/nmbd" ] || die "no installed nmbd in $BINDIR: run install.sh first"
if ! [ -r "$BINSRC/nmbd" ] || ! elf_ok "$BINSRC/nmbd"; then die "$BINSRC/nmbd is not an ELF for $(uname -m)"; fi

# installed_here: "source destination" for every nmb binary of folder $1 that --bin-dir also has
# (nmb-netd, nmb-cli, the parts in BINDIR; the nmb-*-apply helpers in LIBDIR). Names are matched
# against a fixed pattern, so no file name from the folder reaches a command unchecked.
installed_here() {
	local f name
	for f in "$ROOT$1"/nmb*; do
		name=${f##*/}
		if ! [[ $name =~ ^nmb(d|-[a-z0-9]+(-[a-z0-9]+)*)$ ]] || [ -L "$f" ] || ! [ -f "$f" ]; then continue; fi
		if [ -f "$BINSRC/$name" ] && ! [ -L "$BINSRC/$name" ] && elf_ok "$BINSRC/$name"; then echo "$BINSRC/$name $1/$name"; fi
	done
}

# targets: "source destination" for every file to replace (only those installed now).
targets() {
	local id kind name
	installed_here "$BINDIR"
	installed_here "$LIBDIR"
	while read -r id; do
		while read -r kind name; do
			if [ "$kind" != bin ] || [ ! -r "$BINSRC/$name" ]; then continue; fi
			if [ -e "$ROOT$KIT/bin/$name" ]; then echo "$BINSRC/$name $KIT/bin/$name"; fi
		done < <(kit_sources "$id")
	done < <(cat_installable)
}

mapfile -t PAIRS < <(targets | sort -u)
NETD_WAS=0
if [ "$FAKE" = 0 ] && systemctl is-active --quiet "$NETD_UNIT"; then NETD_WAS=1; fi
# The shipped add-on files are replaced whole (they are data: the old nmbd reads the same
# formats, so the way back leaves them).
install_addons
for pair in "${PAIRS[@]}"; do
	read -r src dst <<<"$pair"
	act cp -a -- "$ROOT$dst" "$ROOT$dst$OLD_SUFFIX"
	act install -m 0755 -- "$src" "$ROOT$dst"
done

go_back() {
	local pair src dst
	warn "$1: going back to the old files"
	for pair in "${PAIRS[@]}"; do
		read -r src dst <<<"$pair"
		install -m 0755 -- "$ROOT$dst$OLD_SUFFIX" "$ROOT$dst"
	done
	if [ "$NETD_WAS" = 1 ]; then systemctl restart "$NETD_UNIT" || true; fi
	systemctl restart "$UNIT" || true
	exit 1
}

# wait_ready UNIT [MARK]: polls until UNIT is active (and MARK is in its journal since SINCE),
# for at most START_WAIT seconds; a failed unit ends the wait at once.
wait_ready() {
	local end=$((SECONDS + START_WAIT))
	while [ "$SECONDS" -lt "$end" ]; do
		if systemctl is-failed --quiet "$1"; then return 1; fi
		if systemctl is-active --quiet "$1" &&
			{ [ -z "${2:-}" ] || journalctl -u "$1" --since "@$SINCE" -o cat --no-pager 2>/dev/null | grep -F -- "$2" >/dev/null; }; then
			return 0
		fi
		sleep 0.5
	done
	return 1
}

if [ "$DRY" = 1 ] || [ "$FAKE" = 1 ]; then
	MARK='fake root'
	[ "$DRY" = 1 ] && MARK=dry-run
	say "[$MARK] would restart $UNIT and check it is active and its web listener is up"
	say "files: ${#PAIRS[@]} replaced (old ones kept with the suffix $OLD_SUFFIX)"
	exit 0
fi
SINCE=$(date +%s)
if [ "$NETD_WAS" = 1 ]; then
	systemctl restart "$NETD_UNIT" || go_back "$NETD_UNIT restart failed"
	wait_ready "$NETD_UNIT" || go_back "$NETD_UNIT not active within ${START_WAIT}s"
fi
systemctl restart "$UNIT" || go_back 'restart failed'
wait_ready "$UNIT" web_listen_ok || go_back "$UNIT not active with web_listen_ok within ${START_WAIT}s"
# The parts whose binary was replaced restart only if they run (try-restart).
for id in $(cat_installable); do
	units=$(cat_get "$id" 4 | tr , ' ')
	for name in $(cat_get "$id" 3 | tr , ' '); do
		if [ -n "$units" ] && [ -e "$BINDIR/$name$OLD_SUFFIX" ]; then
			# shellcheck disable=SC2086 # unit names of the fixed catalog, split on purpose
			systemctl try-restart -- $units || warn "part $id: restart failed (systemctl status $units)"
		fi
	done
done
say "updated: nmbd $(sha256sum "$BINDIR/nmbd" | cut -c1-16), ${#PAIRS[@]} files; old ones kept with the suffix $OLD_SUFFIX"
