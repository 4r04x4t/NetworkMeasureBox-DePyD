# shellcheck shell=bash
# The base-service steps of install.sh (package INSTFIX2): the root helpers, nmb-netd and the
# Ookla runner, as packaging/README.md's manual steps. Sourced after install-steps.sh, never run.
# Globals read: ROOT DRY FAKE BINSRC BASE_ROWS OOKLA_DIRS TMPFILES and the paths of paths_init.

# check_base_files: the base services' kit files are there and their folders are no links; a
# binary missing from --bin-dir is only reported (install_base skips that row).
check_base_files() {
	local id kind bin units _en u d
	while read -r id kind bin units _en; do
		for u in ${units//,/ }; do [ -r "$PKG_DIR/systemd/$u" ] || die "kit file $PKG_DIR/systemd/$u is missing"; done
		if [ "$kind" = program ]; then [ -r "$PKG_DIR/sysusers.d/$bin.conf" ] || die "kit file $PKG_DIR/sysusers.d/$bin.conf is missing"; fi
		[ -r "$BINSRC/$bin" ] || say "note: $bin is not in $BINSRC: $id will not be installed"
	done <<<"$BASE_ROWS"
	[ -r "$PKG_DIR/tmpfiles.d/nmb-helpers.conf" ] || die "kit file $PKG_DIR/tmpfiles.d/nmb-helpers.conf is missing"
	for d in /var/lib/nmbd/sysact /var/lib/nmbd/botact /var/lib/nmbd/maint /var/lib/nmbd/update "${OOKLA_DIRS[@]}"; do
		check "folder $d" "$(rc test ! -L "$ROOT$d")" "$d is no link"
	done
}

# install_base: the root helpers (sysact, botact, maint, update), nmb-netd and the Ookla runner
# with their units and folders, as packaging/README.md's manual steps (package INSTFIX2). A row
# whose binary is not in --bin-dir is skipped with a warning: nmbd measures without it.
BASE_PLACED=() BASE_ON=() BASE_SKIPPED=()
install_base() {
	local id kind bin units en u on
	say 'installing the root helpers, nmb-netd and the Ookla runner'
	while read -r id kind bin units en; do
		if [ ! -r "$BINSRC/$bin" ]; then
			warn "$bin is not in $BINSRC: $id is not installed"
			BASE_SKIPPED+=("$id")
			continue
		fi
		case "$kind" in
		helper)
			nmbd_dir "/var/lib/nmbd/$id"
			act install -m 0755 -- "$BINSRC/$bin" "$ROOT$LIBDIR/$bin"
			;;
		program)
			act install -D -m 0755 -- "$BINSRC/$bin" "$ROOT$BINDIR/$bin"
			act install -D -m 0644 -- "$PKG_DIR/sysusers.d/$bin.conf" "$ROOT$SYSUSERS_DIR/$bin.conf"
			sysusers "$SYSUSERS_DIR/$bin.conf"
			;;
		esac
		for u in ${units//,/ }; do
			unit_in "$PKG_DIR/systemd/$u" "$u"
			BASE_PLACED+=("$u")
		done
		if [ "$en" != - ]; then IFS=, read -ra on <<<"$en" && BASE_ON+=("${on[@]}"); fi
		if [ "$id" = ookla ]; then root_dirs "${OOKLA_DIRS[@]}"; fi
	done <<<"$BASE_ROWS"
	# The helpers' state folders before their first run (README step 5 of the bot page).
	act install -D -m 0644 -- "$PKG_DIR/tmpfiles.d/nmb-helpers.conf" "$ROOT$TMPFILES"
	if [ "$FAKE" = 1 ]; then
		act systemd-tmpfiles --root "$ROOT" --create "$TMPFILES"
	else
		act systemd-tmpfiles --create "$TMPFILES"
	fi
}

# nmbd_dir DIR: a request folder of nmbd's (its filter refuses mkdir): nmbd:nmbd 0700, no link.
nmbd_dir() {
	if [ -L "$ROOT$1" ]; then die "$1 is a link: refused (remove it by hand)"; fi
	act install -d -m 0700 -- "$ROOT$1"
	own nmbd:nmbd "$ROOT$1"
	if [ "$DRY" = 0 ]; then chmod 0700 "$ROOT$1"; fi
}

# root_dirs DIR...: root's folders, 0755, no link.
root_dirs() {
	local d
	for d in "$@"; do
		if [ -L "$ROOT$d" ]; then die "$d is a link: refused (remove it by hand)"; fi
		act install -d -m 0755 -- "$ROOT$d"
		own 0:0 "$ROOT$d"
	done
}

# start_base: the enabled base units, nmb-netd restarted so a rerun runs the new binary. One that
# does not start is listed; nmbd measures without it.
start_base() {
	local u
	for u in "${BASE_ON[@]}"; do
		if [ "$u" = nmb-netd.service ]; then
			systemctl restart "$u" || { warn "$u did not start (journalctl -u $u)"; PART_FAILS+=("$u"); }
		else
			systemctl start "$u" || { warn "$u did not start (journalctl -u $u)"; PART_FAILS+=("$u"); }
		fi
	done
}
