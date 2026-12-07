#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Install the NetworkMeasureBox measuring daemon nmbd (general build, x86-64 or arm64) as the
# systemd service nmbd.service, the kit of optional parts with its root helper, the base services
# (root helpers nmb-sysact/botact/maint/update-apply, nmb-netd, the Ookla runner's units, not
# enabled), and the parts the owner chooses. Idempotent: a second run keeps the first run's backup and pre-install record
# and only puts the files in place again.
#
# Usage:  sudo ./install.sh --bin-dir DIR CHOICE [--dry-run] [--no-start]
#         ./install.sh --bin-dir DIR CHOICE --dry-run    (as any user: read-only checks + plan)
#   DIR      the built binaries: nmbd, nmb-components-apply, and the parts' binaries (nmb-bot,
#            nmb-iperf3, ...); a part whose binary is missing can not be chosen.
#   CHOICE   --components a,b | --recommended | --none; on a terminal without one: a checklist.
#   Test harness only:  --root DIR   every path below DIR (fake tree; system commands are the
#                                    harness's stubs on PATH)
#
# No password is asked or set: the web page starts with the factory login admin/admin and asks
# for a new password at the first login. Never touched: the remote login service, the packet
# filter or any network setting, other units. After the start it checks that the remote login
# service is still active and port 22 still listens, and runs uninstall.sh (the way back) when not.
# Exit: 0 installed and measuring; 1 refused by a check or a post-check failed (way back run);
#       4 nmbd installed and measuring, but a chosen part was refused or failed (listed).
set -Eeuo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
# shellcheck source=choose.sh
. "$HERE/choose.sh"
# shellcheck source=install-steps.sh
. "$HERE/install-steps.sh"
# shellcheck source=base-steps.sh
. "$HERE/base-steps.sh"

USAGE='usage: install.sh --bin-dir DIR (--components a,b | --recommended | --none) [--dry-run] [--no-start]'
ROOT='' DRY=0 FAKE=0 BINSRC='' START=1 MODE=ask LIST=''
set_mode() {
	[ "$MODE" = ask ] || die "give only one of --components, --recommended, --none"
	MODE=$1
}
while [ "$#" -gt 0 ]; do
	case "$1" in
	--bin-dir) BINSRC=${2:?$USAGE}; shift 2 ;;
	--components) set_mode list; LIST=${2:?$USAGE}; shift 2 ;;
	--recommended) set_mode recommended; shift ;;
	--none) set_mode none; shift ;;
	--dry-run) DRY=1; shift ;;
	--no-start) START=0; shift ;;
	--root) ROOT=${2:?$USAGE}; FAKE=1; shift 2 ;;
	*) die "unknown option $1 ($USAGE)" ;;
	esac
done
[ -n "$BINSRC" ] || die "no --bin-dir DIR given ($USAGE)"
BINSRC=$(cd -- "$BINSRC" && pwd) || die "--bin-dir $BINSRC is not a folder"
paths_init
need_root
resolve_choice "$MODE" "$LIST"
say "parts chosen: ${CHOSEN[*]:-none}"

WAIT=${NMB_WAIT_SECS:-180}
TS=$(date -u +%Y%m%dT%H%M%SZ)

run_checks
make_record
install_nmbd
install_kit
install_base
install_addons
enable_units
if [ "$START" = 1 ]; then start_and_check; fi
apply_parts
finish
