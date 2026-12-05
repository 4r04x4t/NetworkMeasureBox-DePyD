#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Replace the installed nmbd, the components helper, the kit binaries and the binaries of the
# parts already installed with the ones in --bin-dir; settings and data stay. When nmbd does not
# come up (unit active and its web listener in the journal), every replaced file goes back.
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
START_WAIT=${NMB_UPDATE_WAIT_SECS:-8}
OLD_SUFFIX=.previous

[ -e "$ROOT$BINDIR/nmbd" ] || die "no installed nmbd in $BINDIR: run install.sh first"
if ! [ -r "$BINSRC/nmbd" ] || ! elf_ok "$BINSRC/nmbd"; then die "$BINSRC/nmbd is not an ELF for $(uname -m)"; fi

# targets: "source destination" for every file to replace (only those installed now).
targets() {
	local id kind name
	echo "$BINSRC/nmbd $BINDIR/nmbd"
	if [ -e "$ROOT$LIBDIR/$COMP_HELPER" ]; then echo "$BINSRC/$COMP_HELPER $LIBDIR/$COMP_HELPER"; fi
	while read -r id; do
		while read -r kind name; do
			if [ "$kind" != bin ] || [ ! -r "$BINSRC/$name" ]; then continue; fi
			if [ -e "$ROOT$KIT/bin/$name" ]; then echo "$BINSRC/$name $KIT/bin/$name"; fi
			if [ -e "$ROOT$BINDIR/$name" ]; then echo "$BINSRC/$name $BINDIR/$name"; fi
		done < <(kit_sources "$id")
	done < <(cat_installable)
}

mapfile -t PAIRS < <(targets)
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
	systemctl restart "$UNIT" || true
	exit 1
}

if [ "$DRY" = 1 ] || [ "$FAKE" = 1 ]; then
	MARK='fake root'
	[ "$DRY" = 1 ] && MARK=dry-run
	say "[$MARK] would restart $UNIT and check it is active and its web listener is up"
	say "files: ${#PAIRS[@]} replaced (old ones kept with the suffix $OLD_SUFFIX)"
	exit 0
fi
systemctl restart "$UNIT" || go_back 'restart failed'
sleep "$START_WAIT"
LOG=$(journalctl -u "$UNIT" -n 30 --no-pager 2>/dev/null || true)
systemctl is-active --quiet "$UNIT" || go_back "$UNIT is not active"
[[ $LOG == *web_listen_ok* ]] || go_back 'no web_listen_ok in the journal'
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
