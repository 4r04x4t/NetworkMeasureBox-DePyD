# shellcheck shell=bash disable=SC2034
# Shared helpers of the NetworkMeasureBox install kit (install.sh, uninstall.sh, update.sh,
# enable.sh). Sourced, never run.
#
# ROOT    "" on the real machine; a fake root folder in the test harness (--root DIR). Every
#         path the scripts read or write is "$ROOT/..." so a fake tree is all they touch.
# FAKE    1 when ROOT is set: no chown, no root check, no ELF check of the binaries.
# DRY     1 with --dry-run: every action is printed, nothing is changed.

NMB_UID=372
UNIT=nmbd.service
COMP_PATH_UNIT=nmb-components.path
COMP_SERVICE=nmb-components.service
COMP_HELPER=nmb-components-apply
POINTER=/var/backups/nmb-install.current
COMP_STATE=/var/lib/nmb-components
COMP_WANT_DIR=/var/lib/nmbd/components
UNIT_DIR=/etc/systemd/system
WANTS_DIR=/etc/systemd/system/multi-user.target.wants
# The distributions the kit was run on (os-release "ID VERSION_ID" patterns).
TESTED_OS='ubuntu 26.04, debian 13, bazzite, fedora, almalinux 10, rhel 10'

KIT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
PKG_DIR=$(dirname -- "$KIT_DIR")
CATALOG=$KIT_DIR/components.tsv
# ADDON_SRC: the add-on files shipped with NMB (the repository's addons/{theme,cli}; package
# ADDONS-FIX). They go to <lib>/addons/{theme,cli}: nmbd offers the themes on /appearance through
# its checker, nmbd --status reads a CLI scheme named by NMB_CLI_COLORS.
ADDON_SRC=$(dirname -- "$PKG_DIR")/addons
ADDON_KINDS='theme cli'
ADDON_NAME='^[a-z][a-z0-9-]{0,31}\.(json|nmbtheme)(\.sig)?$'
# BASE_ROWS: the services every install carries beside nmbd (package INSTFIX2), placed as the
# manual steps of packaging/README.md place them. One row each:
#   id kind binary units(comma) enabled-units(comma or -)
# kind helper: <lib>/<binary>, request folder /var/lib/nmbd/<id> (nmbd's, 0700).
# kind program: <bin>/<binary>, sysusers file <binary>.conf, state folders root's 0755.
# Ookla's units are placed but never enabled: the owner accepts its terms on /speed/engines first.
BASE_ROWS='sysact helper nmb-sysact-apply nmb-sysact.path,nmb-sysact.service nmb-sysact.path
botact helper nmb-botact-apply nmb-botact.path,nmb-botact.service nmb-botact.path
maint helper nmb-maint-apply nmb-maint.path,nmb-maint.service,nmb-maint.timer,nmb-crashscan.service,nmb-crashscan.timer nmb-maint.path,nmb-maint.timer,nmb-crashscan.timer
update helper nmb-update-apply nmb-update.path,nmb-update.service nmb-update.path
netd program nmb-netd nmb-netd.service nmb-netd.service
ookla program nmb-ookla nmb-ookla.service,nmb-ookla-install.service,nmb-ookla-withdraw.service -'
OOKLA_DIRS=(/var/lib/nmb-ookla /var/lib/nmb-ookla/1.2.0)
TMPFILES=/etc/tmpfiles.d/nmb-helpers.conf
BOT_SECRET=/etc/nmb/bot-secret

say() { printf 'nmb-install: %s\n' "$*"; }
warn() { printf 'nmb-install: WARNING: %s\n' "$*" >&2; }
die() {
	printf 'nmb-install: REFUSED: %s\n' "$*" >&2
	exit 1
}

# paths_init: the places that depend on the system kind. Image-based systems (Bazzite, Fedora
# ostree) keep /usr read-only: binaries go to /usr/local/bin, the kit to /usr/local/lib/nmbd.
# Call after ROOT is known.
paths_init() {
	if [ -e "$ROOT/run/ostree-booted" ]; then
		BINDIR=/usr/local/bin LIBDIR=/usr/local/lib/nmbd
	else
		BINDIR=/usr/bin LIBDIR=/usr/lib/nmbd
	fi
	KIT=$LIBDIR/kit
	# README's sysusers place; /usr is read-only on ostree, so /etc there.
	SYSUSERS_DIR=/usr/lib/sysusers.d
	if [ -e "$ROOT/run/ostree-booted" ]; then SYSUSERS_DIR=/etc/sysusers.d; fi
	COMPLETION=/usr/share/bash-completion/completions/nmb-cli
	# Every path the install may create or change. The pre-install state of each is recorded
	# in the manifest, and the uninstall proves each is back to it.
	TOUCHED=(
		"$BINDIR/nmbd"
		"$LIBDIR"
		/etc/sysusers.d/nmbd.conf
		/etc/sysctl.d/90-nmbd-ping.conf
		/etc/nmb
		/etc/nmb/nmb.conf
		/etc/nmb/web-login
		"$COMPLETION"
		"$UNIT_DIR/$UNIT"
		"$WANTS_DIR/$UNIT"
		"$UNIT_DIR/$COMP_PATH_UNIT"
		"$UNIT_DIR/$COMP_SERVICE"
		"$WANTS_DIR/$COMP_PATH_UNIT"
		/var/lib/nmbd
		"$COMP_STATE"
		"$BINDIR/nmb-netd" "$BINDIR/nmb-ookla"
		"$SYSUSERS_DIR/nmb-netd.conf" "$SYSUSERS_DIR/nmb-ookla.conf"
		"$TMPFILES"
		/var/lib/nmb-sysact /var/lib/nmb-botact /var/lib/nmb-maint /var/lib/nmb-netd /var/lib/nmb-ookla
		/etc/passwd /etc/group /etc/shadow /etc/gshadow
		/etc/passwd- /etc/group- /etc/shadow- /etc/gshadow-
	)
	local b
	for b in $(base_units); do TOUCHED+=("$UNIT_DIR/$b"); done
	for b in $(base_enabled); do TOUCHED+=("$(wants_dir "$b")/$b"); done
}

# base_units: every unit file of BASE_ROWS, one per line; base_enabled: the enabled ones.
base_units() { awk '{print $4}' <<<"$BASE_ROWS" | tr ',' '\n'; }
base_enabled() { awk '$5 != "-" {print $5}' <<<"$BASE_ROWS" | tr ',' '\n'; }

# wants_dir UNIT: where systemctl enable puts the unit's link (its WantedBy target).
wants_dir() {
	case "$1" in *.timer) echo /etc/systemd/system/timers.target.wants ;; *) echo "$WANTS_DIR" ;; esac
}

# act CMD...: run a changing command, or print it in dry-run mode.
act() {
	if [ "$DRY" = 1 ]; then
		printf 'nmb-install: [dry-run] would run: %s\n' "$*"
		return 0
	fi
	"$@"
}

# install_addons: <lib>/addons/{theme,cli} are filled anew with the shipped add-on files: only
# regular files (no link) whose name is an add-on name, root's, mode 0644. Used by install.sh
# and update.sh; uninstall.sh removes them with <lib>.
install_addons() {
	local kind f name dst=$ROOT$LIBDIR/addons
	if [ ! -d "$ADDON_SRC" ]; then
		say "no add-on files next to the kit ($ADDON_SRC): none shipped"
		return 0
	fi
	say "installing the shipped add-ons in $LIBDIR/addons"
	act rm -rf -- "$dst"
	act install -d -m 0755 -- "$dst"
	for kind in $ADDON_KINDS; do
		act install -d -m 0755 -- "$dst/$kind"
		for f in "$ADDON_SRC/$kind"/*; do
			name=${f##*/}
			if [ ! -f "$f" ] || [ -L "$f" ] || ! [[ $name =~ $ADDON_NAME ]]; then continue; fi
			act install -m 0644 -- "$f" "$dst/$kind/$name"
		done
	done
}

# own UID:GID PATH: chown on the real machine only; a link is changed itself, never followed.
own() {
	if [ "$FAKE" = 1 ]; then return 0; fi
	act chown -h "$1" "$2"
}

# need_root: refuse a real, changing run as another user.
need_root() {
	if [ "$FAKE" = 0 ] && [ "$DRY" = 0 ] && [ "$(id -u)" != 0 ]; then die 'run with sudo (or use --dry-run)'; fi
}

# arch_em: the ELF e_machine (little-endian hex) of this machine, or "none".
arch_em() {
	case "$(uname -m)" in aarch64) echo b700 ;; x86_64) echo 3e00 ;; *) echo none ;; esac
}

# elf_ok PATH: a 64-bit little-endian ELF for this machine (always true in a fake tree).
elf_ok() {
	local hdr
	if [ "$FAKE" = 1 ]; then return 0; fi
	hdr=$(od -An -tx1 -N20 -- "$1" | tr -d ' \n')
	[ "${hdr:0:10}" = 7f454c4602 ] && [ "${hdr:36:4}" = "$(arch_em)" ]
}

# os_tested: true when os-release names a distribution of TESTED_OS.
os_version() {
	# shellcheck disable=SC1091
	(. "$ROOT/etc/os-release" 2>/dev/null && printf '%s %s' "${ID:-?}" "${VERSION_ID:-?}")
}
os_tested() {
	case "$1" in 'ubuntu 26.04' | 'debian 13' | bazzite\ * | fedora\ * | 'almalinux 10'* | 'rhel 10'*) return 0 ;; esac
	return 1
}

# state PATH: one manifest line for the path as it is now under ROOT:
#   path<TAB>kind<TAB>sha256<TAB>mode<TAB>owner
# kind is absent, file, dir or link; for a dir the hash covers the sorted list of its names.
state() {
	local p=$1 f=$ROOT$1 kind sum mode ownr
	if [ -L "$f" ]; then
		kind="link"
		sum=$(readlink -- "$f" | sha256sum | cut -d' ' -f1)
	elif [ -f "$f" ]; then
		kind="file"
		sum=$(sha256sum -- "$f" | cut -d' ' -f1)
	elif [ -d "$f" ]; then
		kind="dir"
		sum=$(cd -- "$f" && find . -mindepth 1 | LC_ALL=C sort | sha256sum | cut -d' ' -f1)
	else
		printf '%s\tabsent\t-\t-\t-\n' "$p"
		return 0
	fi
	mode=$(stat -c '%a' -- "$f")
	ownr=$(stat -c '%u:%g' -- "$f")
	if [ "$FAKE" = 1 ]; then ownr=fake; fi
	printf '%s\t%s\t%s\t%s\t%s\n' "$p" "$kind" "$sum" "$mode" "$ownr"
}

# ping_range: the kernel's present net.ipv4.ping_group_range, as "LOW HIGH".
ping_range() {
	local lo hi
	read -r lo hi _ <"$ROOT/proc/sys/net/ipv4/ping_group_range" || return 1
	printf '%s %s\n' "$lo" "$hi"
}

# listening PORT: true when a TCP socket listens on that port.
listening() {
	[ -n "$(ss -Hltn "sport = :$1" 2>/dev/null)" ]
}

# remote_login_ok: the remote login service is active and port 22 listens (the owner's standing
# rule: the kit only looks, it never changes that service). Read-only.
remote_login_ok() {
	local u ok=0
	for u in ssh.service sshd.service ssh.socket; do
		if systemctl is-active --quiet "$u" 2>/dev/null; then ok=1; fi
	done
	[ "$ok" = 1 ] && listening 22
}

# user_line NAME: the passwd line of NAME from the (fake) /etc/passwd, or nothing.
user_line() { awk -F: -v n="$1" '$1 == n' "$ROOT/etc/passwd" 2>/dev/null; }
group_line() { awk -F: -v n="$1" '$1 == n' "$ROOT/etc/group" 2>/dev/null; }
uid_line() { awk -F: -v n="$1" '$3 == n' "$ROOT/etc/passwd" 2>/dev/null; }
gid_line() { awk -F: -v n="$1" '$3 == n' "$ROOT/etc/group" 2>/dev/null; }
