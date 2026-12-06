# shellcheck shell=bash
# The steps of install.sh, one function each, in the order install.sh calls them. Sourced after
# lib.sh and choose.sh, never run. Globals read: ROOT DRY FAKE BINSRC START WAIT TS CHOSEN and
# the paths of paths_init.

FAILS=0
# check NAME RESULT(0/1) TEXT
check() {
	if [ "$2" = 0 ]; then say "check ok:   $1: $3"; else
		printf 'nmb-install: check FAIL: %s: %s\n' "$1" "$3" >&2
		FAILS=$((FAILS + 1))
	fi
}
rc() { if "$@"; then echo 0; else echo 1; fi; }

# ---------------------------------------------------------------- checks (read-only)
check_files() {
	local f b
	for f in "$PKG_DIR/systemd/$UNIT" "$PKG_DIR/sysusers.d/nmbd.conf" "$PKG_DIR/nmbd-ping-range.sh" \
		"$PKG_DIR/systemd/$COMP_PATH_UNIT" "$PKG_DIR/systemd/$COMP_SERVICE" "$CATALOG"; do
		[ -r "$f" ] || die "kit file $f is missing"
	done
	check architecture "$(rc test "$(arch_em)" != none)" "uname -m = $(uname -m) (needs aarch64 or x86_64)"
	for b in nmbd "$COMP_HELPER"; do
		if [ ! -r "$BINSRC/$b" ]; then
			check binary 1 "$BINSRC/$b cannot be read"
		else
			check binary "$(rc elf_ok "$BINSRC/$b")" "$BINSRC/$b (an ELF for $(uname -m) is needed)"
		fi
	done
	check "request folder" "$(rc test ! -L "$ROOT$COMP_WANT_DIR")" "$COMP_WANT_DIR is no link"
	check_base_files
	check components "$(rc check_chosen)" "kit files of the chosen parts: ${CHOSEN[*]:-none}"
}

check_system() {
	local secc=$ROOT/proc/sys/kernel/seccomp/actions_avail ver
	if [ -r "$secc" ] && grep -qw errno "$secc" && grep -qw kill_process "$secc"; then
		check seccomp 0 "kernel offers seccomp filters ($(cat "$secc"))"
	else
		check seccomp 1 "the kernel has no seccomp filter support ($secc); nmbd refuses to start without its filter"
	fi
	ver=$(os_version)
	check os "$(rc os_tested "$ver")" "os-release: $ver (tested on $TESTED_OS)"
	check_space
	check_ids
	check_port
	check_ping_range
	check "port 22" "$(rc remote_login_ok)" "remote login service active and TCP 22 listening (must stay so)"
	local c
	for c in systemctl systemd-sysusers systemd-tmpfiles systemd-analyze sysctl ss sha256sum userdel groupdel; do
		command -v "$c" >/dev/null 2>&1 || check tools 1 "command $c is missing"
	done
}

free_kib() {
	local d="$ROOT$1"
	while [ ! -e "$d" ]; do d=$(dirname -- "$d"); done
	df -Pk -- "$d" | awk 'NR==2 {print $4}'
}

check_space() {
	local spec d need have
	for spec in "$BINDIR:102400" /var/lib:204800 /var/backups:204800 /etc:1024; do
		d=${spec%%:*} need=${spec##*:}
		have=$(free_kib "$d")
		check "free space $d" "$(rc test "$have" -ge "$need")" "$((have / 1024)) MiB free (needs $((need / 1024)) MiB)"
	done
}

check_ids() {
	local ok=0
	U_NOW=$(uid_line "$NMB_UID") G_NOW=$(gid_line "$NMB_UID") UN_NOW=$(user_line nmbd) GN_NOW=$(group_line nmbd)
	case "$U_NOW" in '' | nmbd:*) ;; *) ok=1 ;; esac
	case "$G_NOW" in '' | nmbd:*) ;; *) ok=1 ;; esac
	if [ -n "$UN_NOW" ] && [ "$(cut -d: -f3 <<<"$UN_NOW")" != "$NMB_UID" ]; then ok=1; fi
	if [ -n "$GN_NOW" ] && [ "$(cut -d: -f3 <<<"$GN_NOW")" != "$NMB_UID" ]; then ok=1; fi
	check "id $NMB_UID" "$ok" "uid: ${U_NOW:-free}; gid: ${G_NOW:-free}; user nmbd: ${UN_NOW:-none}; group nmbd: ${GN_NOW:-none}"
}

check_port() {
	RUNNING=0
	if systemctl is-active --quiet "$UNIT" 2>/dev/null; then RUNNING=1; fi
	if ! listening 8080; then
		check "port 8080" 0 "TCP 8080 is free"
	elif [ "$RUNNING" = 1 ]; then
		check "port 8080" 0 "TCP 8080 is in use by the running nmbd"
	else
		check "port 8080" 1 "TCP 8080 is in use by another program: the web page could not open"
	fi
}

check_ping_range() {
	local pg lo hi
	RANGE=$(ping_range || echo '?')
	pg=$(cut -d: -f3 <<<"$GN_NOW")
	pg=${pg:-$NMB_UID}
	read -r lo hi <<<"$RANGE" || true
	if [ "${lo:-x}" -le "$pg" ] 2>/dev/null && [ "$pg" -le "${hi:-x}" ] 2>/dev/null; then
		check ping_group_range 0 "'$RANGE' already holds group $pg: nothing will be changed"
		RANGE_ACTION=none
	elif [ "$RANGE" = '1 0' ]; then
		check ping_group_range 0 "'$RANGE' (kernel default): drop-in 90-nmbd-ping.conf will give the socket to group $pg only"
		RANGE_ACTION=dropin
	else
		check ping_group_range 1 "'$RANGE' was set by someone and does not hold group $pg: decide by hand first (nmbd would not ping)"
		RANGE_ACTION=refused
	fi
}

run_checks() {
	check_files
	check_system
	if [ "$FAILS" -gt 0 ]; then die "$FAILS check(s) failed; nothing was changed"; fi
	say 'all checks passed'
}

# ---------------------------------------------------------------- backup and pre-install record
make_record() {
	local p
	if [ -e "$ROOT$POINTER" ] && [ ! -r "$ROOT$POINTER" ] && [ "$DRY" = 1 ]; then
		BK='(root only)'
		say "earlier install found ($POINTER, root only): its backup and pre-install record would be kept"
		return 0
	fi
	if [ -s "$ROOT$POINTER" ]; then
		BK=$(cat "$ROOT$POINTER")
		say "earlier install found: keeping its backup and pre-install record $BK"
		record_new_paths
		return 0
	fi
	BK=/var/backups/nmb-install-$TS
	say "backup and pre-install record: $BK"
	if [ "$DRY" = 1 ]; then
		say "[dry-run] would record the state of: ${TOUCHED[*]}"
		say "[dry-run] would record sysctl net.ipv4.ping_group_range = '$RANGE' and users/groups nmbd, $NMB_UID"
		return 0
	fi
	mkdir -p "$ROOT$BK/files" && chmod 0700 "$ROOT$BK" "$ROOT$BK/files"
	: >"$ROOT$BK/manifest.tsv"
	for p in "${TOUCHED[@]}"; do record_path "$p"; done
	printf '%s\n' "$RANGE" >"$ROOT$BK/ping_group_range"
	printf 'user:%s\ngroup:%s\nuid%s:%s\ngid%s:%s\n' "$UN_NOW" "$GN_NOW" "$NMB_UID" "$U_NOW" "$NMB_UID" "$G_NOW" >"$ROOT$BK/users.txt"
	printf 'installed %s from %s (nmbd sha256 %s)\n' "$TS" "$BINSRC" "$(sha256sum <"$BINSRC/nmbd" | cut -d' ' -f1)" >"$ROOT$BK/README"
	printf '%s\n' "$BK" >"$ROOT$POINTER"
	chmod 0600 "$ROOT$POINTER"
}

record_path() {
	state "$1" >>"$ROOT$BK/manifest.tsv"
	if [ -e "$ROOT$1" ] || [ -L "$ROOT$1" ]; then
		mkdir -p "$ROOT$BK/files$(dirname -- "$1")"
		cp -a -- "$ROOT$1" "$ROOT$BK/files$1"
	fi
}

# record_new_paths: a rerun over a record made by an older kit adds the paths this kit touches
# and that record lacks, in their state now, so the way back covers them too.
record_new_paths() {
	local p
	[ -r "$ROOT$BK/manifest.tsv" ] || return 0
	for p in "${TOUCHED[@]}"; do
		if cut -f1 "$ROOT$BK/manifest.tsv" | grep -qxF -- "$p"; then continue; fi
		if [ "$DRY" = 1 ]; then say "[dry-run] would add $p to the pre-install record"; else record_path "$p"; fi
	done
}

# ---------------------------------------------------------------- install
way_back() {
	trap - ERR
	printf 'nmb-install: FAILED: %s; running the way back (uninstall.sh)\n' "$1" >&2
	if [ "$FAKE" = 1 ]; then "$KIT_DIR/uninstall.sh" --root "$ROOT" || true; else "$KIT_DIR/uninstall.sh" || true; fi
	exit 1
}

# unit_in SRC NAME: put a unit file in place, with the ostree folders on an ostree system.
unit_in() {
	act install -D -m 0644 -- "$1" "$ROOT$UNIT_DIR/$2"
	if [ "$DRY" = 0 ] && [ "$BINDIR" != /usr/bin ]; then
		sed -i -e "s#/usr/bin/#$BINDIR/#g" -e "s#/usr/lib/nmbd/#$LIBDIR/#g" "$ROOT$UNIT_DIR/$2"
	fi
}

install_nmbd() {
	# A step that fails from here on takes the way back, so no half install stays.
	if [ "$DRY" = 0 ]; then trap 'way_back "the step at line $LINENO failed"' ERR; fi
	say 'installing nmbd'
	if [ "$RUNNING" = 1 ]; then act systemctl stop "$UNIT"; fi
	act install -D -m 0755 -- "$BINSRC/nmbd" "$ROOT$BINDIR/nmbd"
	selinux_step
	act install -D -m 0644 -- "$PKG_DIR/sysusers.d/nmbd.conf" "$ROOT/etc/sysusers.d/nmbd.conf"
	sysusers /etc/sysusers.d/nmbd.conf
	act install -d -m 0755 -- "$ROOT/etc/nmb"
	own 0:0 "$ROOT/etc/nmb"
	act install -d -m 0700 -- "$ROOT/var/lib/nmbd"
	own nmbd:nmbd "$ROOT/var/lib/nmbd"
	if [ "$DRY" = 0 ]; then chmod 0700 "$ROOT/var/lib/nmbd"; fi
	ping_range_step
	write_conf
	completion_step
	unit_in "$PKG_DIR/systemd/$UNIT" "$UNIT"
}

# sysusers FILE: the users of one installed sysusers file.
sysusers() {
	if [ "$FAKE" = 1 ]; then act systemd-sysusers --root "$ROOT" "$ROOT$1"; else act systemd-sysusers "$1"; fi
}

# selinux_step: the targeted policy of Fedora, RHEL and AlmaLinux labels /usr/bin/nmbd as Samba's
# NetBIOS daemon (nmbd_exec_t), so systemd starts this daemon in Samba's domain nmbd_t, which may
# not write /var/lib/nmbd, map its database or connect to port 443 (VPS, AlmaLinux, 2026-12-05).
# A local file-context rule gives the program the plain bin_t label: it then runs as every
# unpackaged service does (unconfined_service_t) and writes its own var_lib_t state. The rule
# is local (semanage), survives policy updates and every later update.sh copy; uninstall.sh
# removes it. Without SELinux, or without semanage, nothing is done.
selinux_step() {
	local f=$BINDIR/nmbd
	if [ "$FAKE" = 1 ] || ! command -v selinuxenabled >/dev/null 2>&1 || ! selinuxenabled; then
		return 0
	fi
	if ! command -v semanage >/dev/null 2>&1; then
		warn "SELinux is on but semanage is missing: $f keeps the policy's label (dnf install policycoreutils-python-utils, then run the installer again)"
		return 0
	fi
	if semanage fcontext -l -C | grep -q "^${f}[[:space:]]"; then
		act semanage fcontext -m -t bin_t -- "$f"
	else
		act semanage fcontext -a -t bin_t -- "$f"
	fi
	act restorecon -F -- "$f"
	act restorecon -RF -- /var/lib/nmbd /var/lib/nmbd-db
}

# completion_step: nmb-cli's bash completion (fixed words only; package CLI-2). A file there
# that is not this kit's is left as it is.
completion_step() {
	local src=$PKG_DIR/completion/nmb-cli.bash dst=$ROOT$COMPLETION
	if [ ! -r "$src" ]; then
		say "bash completion: not in the kit"
		return 0
	fi
	if [ -e "$dst" ] && ! grep -q '^# bash completion for nmb-cli (package CLI-2' "$dst"; then
		say "$COMPLETION exists and is not nmb-cli's: left as it is"
		return 0
	fi
	act install -D -m 0644 -- "$src" "$dst"
}

ping_range_step() {
	local args
	if [ "$RANGE_ACTION" != dropin ]; then
		say "ping_group_range '$RANGE': unchanged"
		return 0
	fi
	args=(--range-file "$ROOT/proc/sys/net/ipv4/ping_group_range" --dropin-dir "$ROOT/etc/sysctl.d")
	if [ "$FAKE" = 1 ]; then args+=(--no-load --gid "$NMB_UID"); fi
	act sh "$PKG_DIR/nmbd-ping-range.sh" "${args[@]}"
}

write_conf() {
	if [ -e "$ROOT/etc/nmb/nmb.conf" ]; then
		say '/etc/nmb/nmb.conf exists: left as it is'
		return 0
	fi
	if [ "$DRY" = 1 ]; then
		say '[dry-run] would write /etc/nmb/nmb.conf (root, 0644): [web] enabled = true, nothing else'
		return 0
	fi
	umask 022
	cat >"$ROOT/etc/nmb/nmb.conf" <<'EOF'
# NetworkMeasureBox settings, written by install.sh. No secrets here.
# The probe pings its four default targets (1.1.1.1, 8.8.8.8, 9.9.9.9, 185.222.222.222) every
# 500 ms. The web page on TCP 8080 starts with the factory login admin/admin and asks for a new
# password at the first login. enable.sh adds scheduled iPerf3 speed tests.
[web]
enabled = true
EOF
	chmod 0644 "$ROOT/etc/nmb/nmb.conf"
	own 0:0 "$ROOT/etc/nmb/nmb.conf"
}

# install_kit: the root helper, the kit it copies parts from (<lib>/kit/{bin,units,sysusers}),
# its path and service units, nmbd's request folder and the helper's state folder.
install_kit() {
	local id kind name src
	say "installing the kit of optional parts in $LIBDIR"
	act install -d -m 0755 -- "$ROOT$LIBDIR" "$ROOT$KIT" "$ROOT$KIT/bin" "$ROOT$KIT/units" "$ROOT$KIT/sysusers"
	act install -m 0755 -- "$BINSRC/$COMP_HELPER" "$ROOT$LIBDIR/$COMP_HELPER"
	while read -r id; do
		while read -r kind name; do
			src=$(kit_src "$kind" "$name")
			if [ ! -r "$src" ]; then
				say "kit: $id: $name is not in the kit (that part can not be installed here)"
				continue
			fi
			case "$kind" in
			bin) act install -m 0755 -- "$src" "$ROOT$KIT/bin/$name" ;;
			unit) act install -m 0644 -- "$src" "$ROOT$KIT/units/$name" ;;
			sysusers) act install -m 0644 -- "$src" "$ROOT$KIT/sysusers/$name" ;;
			esac
		done < <(kit_sources "$id")
	done < <(cat_rows | cut -f1)
	unit_in "$PKG_DIR/systemd/$COMP_PATH_UNIT" "$COMP_PATH_UNIT"
	unit_in "$PKG_DIR/systemd/$COMP_SERVICE" "$COMP_SERVICE"
	# nmbd owns /var/lib/nmbd: a link there would carry root's chmod and chown elsewhere. nmbd is
	# stopped by now, so the check holds for the two steps after it.
	if [ -L "$ROOT$COMP_WANT_DIR" ]; then die "$COMP_WANT_DIR is a link: refused (remove it by hand)"; fi
	act install -d -m 0700 -- "$ROOT$COMP_WANT_DIR"
	own nmbd:nmbd "$ROOT$COMP_WANT_DIR"
	act install -d -m 0755 -- "$ROOT$COMP_STATE"
}

enable_units() {
	local u
	for u in "$UNIT" "$COMP_SERVICE" "$COMP_PATH_UNIT" "${BASE_PLACED[@]}"; do
		if [ "$FAKE" = 1 ]; then
			act systemd-analyze verify --root "$ROOT" "$ROOT$UNIT_DIR/$u"
		else
			act systemd-analyze verify "$UNIT_DIR/$u"
		fi
	done
	act systemctl daemon-reload
	act systemctl enable "$UNIT" "$COMP_PATH_UNIT" "${BASE_ON[@]}"
}

# ---------------------------------------------------------------- start and post-checks
start_and_check() {
	act systemctl start "$UNIT" "$COMP_PATH_UNIT"
	if [ "$DRY" = 1 ]; then
		say "[dry-run] would wait up to ${WAIT}s for: unit active, nmbd --status answers, a minute file pm-*.txt in /var/lib/nmbd; then check port 22"
		return 0
	fi
	trap - ERR
	start_base
	remote_login_ok || way_back 'the remote login service is not active or port 22 does not listen'
	wait_measuring
	grep -qx 'daemon: ok' "$ROOT$BK/status-first.txt" || warn "nmbd answers but its state is not ok: see $BK/status-first.txt and nmbd --status"
	say "post-check ok: $UNIT active; nmbd --status answers; probe minutes are written; port 22 listens"
}

wait_measuring() {
	local t active=0 status=0 minute=0
	for ((t = 0; t <= WAIT; t += 5)); do
		systemctl is-active --quiet "$UNIT" && active=1 || active=0
		if [ "$active" = 1 ] && [ "$status" = 0 ]; then
			"$ROOT$BINDIR/nmbd" --status >"$ROOT$BK/status-first.txt" 2>&1 || true
			if grep -q '^daemon: ' "$ROOT$BK/status-first.txt" && ! grep -qx 'daemon: unknown' "$ROOT$BK/status-first.txt"; then status=1; fi
		fi
		if [ -n "$(find "$ROOT/var/lib/nmbd" -maxdepth 1 -name 'pm-*.txt' -size +0c 2>/dev/null)" ]; then minute=1; fi
		if [ "$active" = 1 ] && [ "$status" = 1 ] && [ "$minute" = 1 ]; then return 0; fi
		remote_login_ok || way_back 'port 22 stopped answering while nmbd started'
		if [ "$t" -lt "$WAIT" ]; then sleep 5; fi
	done
	[ "$active" = 1 ] || way_back "$UNIT is not active (journalctl -u nmbd)"
	[ "$status" = 1 ] || way_back 'nmbd --status did not answer with a record'
	way_back "no probe minute file in /var/lib/nmbd within ${WAIT}s"
}

# ---------------------------------------------------------------- the chosen parts
# apply_parts: each chosen part through the root helper, as the web page asks it: install, then
# enable (switched on and started) when it has a service and nmbd was started. A refused or
# failed part does not take nmbd's way back: nmbd measures without it.
PART_FAILS=()
apply_parts() {
	local id
	for id in "${CHOSEN[@]}"; do
		if [ "$id" = tailscale ]; then tailscale_program || { PART_FAILS+=("$id"); continue; }; fi
		helper install "$id" || { PART_FAILS+=("$id"); continue; }
		if [ -z "$(cat_get "$id" 4)" ] || [ "$START" = 0 ]; then continue; fi
		if [ "$id" = bot ] && [ ! -e "$ROOT$BOT_SECRET" ]; then
			say "part bot: installed; it starts once its token is set (System > Telegram bot on the web page writes $BOT_SECRET)"
			continue
		fi
		helper enable "$id" || PART_FAILS+=("$id")
	done
}

helper() {
	local rc=0
	if [ "$FAKE" = 1 ]; then
		say "[fake root] would run: $LIBDIR/$COMP_HELPER $1 $2"
		return 0
	fi
	act "$LIBDIR/$COMP_HELPER" "$1" "$2" || rc=$?
	case "$rc" in
	0) return 0 ;;
	3) warn "part $2: $1 refused by the helper (reason above; audit: $COMP_STATE/audit.log)" ;;
	*) warn "part $2: $1 failed (exit $rc; audit: $COMP_STATE/audit.log)" ;;
	esac
	return 1
}

# tailscale_program: the tailscale part needs Tailscale's own program; it comes from Tailscale's
# signed package repository (packaging/tailscale/install-tailscale.sh), never from the catalog.
tailscale_program() {
	local rc=0
	if command -v tailscale >/dev/null 2>&1; then return 0; fi
	if [ "$DRY" = 1 ] || [ "$FAKE" = 1 ]; then
		say "[$([ "$DRY" = 1 ] && echo dry-run || echo fake root)] would run: sh $PKG_DIR/tailscale/install-tailscale.sh"
		return 0
	fi
	sh "$PKG_DIR/tailscale/install-tailscale.sh" || rc=$?
	case "$rc" in
	0) return 0 ;;
	3) warn 'tailscale: installed, it takes effect after a restart; choose the part again on the web page then' ;;
	*) warn "tailscale: install-tailscale.sh failed (exit $rc)" ;;
	esac
	return 1
}

finish() {
	if [ "$DRY" = 1 ]; then
		say 'dry run done: nothing was changed'
		exit 0
	fi
	say "backup and way back: $BK, $KIT_DIR/uninstall.sh"
	say 'web page: port 8080, factory login admin/admin, a new password is asked at the first login'
	if [ "${#BASE_SKIPPED[@]}" -gt 0 ]; then
		warn "not in --bin-dir, so not installed: ${BASE_SKIPPED[*]} (build them and run the installer again)"
	fi
	if [ "${#PART_FAILS[@]}" -gt 0 ]; then
		warn "nmbd measures; these parts were not applied: ${PART_FAILS[*]} (System > Components on the web page)"
		exit 4
	fi
}
