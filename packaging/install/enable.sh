#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Switch on scheduled iPerf3 speed tests in the installed nmbd (once: a [iperf] section already
# in nmb.conf is left as it is), then restart nmbd. No password is set here: the web page starts
# with the factory login admin/admin and asks for a new password at the first login.
#
# Usage:  sudo ./enable.sh [--iperf-host HOST] [--dry-run]     Test harness only: --root DIR
#   HOST  the iPerf3 server to test against (default: Hurricane Electric's public server).
# Exit: 0 done (nmbd active); 1 refused or nmbd did not come back.
set -Eeuo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"

USAGE='usage: enable.sh [--iperf-host HOST] [--dry-run]'
ROOT='' DRY=0 FAKE=0 HOST=216.218.207.42
HOST_RE='^[A-Za-z0-9]([A-Za-z0-9.:-]{0,252})$'
while [ "$#" -gt 0 ]; do
	case "$1" in
	--iperf-host) HOST=${2:?$USAGE}; shift 2 ;;
	--dry-run) DRY=1; shift ;;
	--root) ROOT=${2:?$USAGE}; FAKE=1; shift 2 ;;
	*) die "unknown option $1 ($USAGE)" ;;
	esac
done
[[ $HOST =~ $HOST_RE ]] || die "--iperf-host '$HOST' is not a host name or address"
paths_init
need_root
CONF=$ROOT/etc/nmb/nmb.conf
[ -f "$CONF" ] || die "$CONF is missing: run install.sh first"

if grep -q '^\[iperf\]' "$CONF"; then
	say "$CONF already has an [iperf] section: left as it is"
elif [ "$DRY" = 1 ]; then
	say "[dry-run] would add [iperf] (server $HOST, every 60 min, download) and [speedtest] to $CONF"
else
	cp -a -- "$CONF" "$CONF.before-enable.$(date -u +%Y%m%dT%H%M%SZ)"
	cat >>"$CONF" <<CONF

[iperf]
automated_enabled = true
target_host = $HOST
target_port = 5201
duration = 10
parallel = 4
auto_direction = download

[speedtest]
schedule_mode = scheduled
iperf3_interval_min = 60
daily_data_limit_mb = 5000
CONF
fi

if [ "$FAKE" = 1 ]; then
	say '[fake root] would restart nmbd'
	exit 0
fi
act systemctl restart "$UNIT"
[ "$DRY" = 1 ] && exit 0
sleep 3
systemctl is-active --quiet "$UNIT" || die "$UNIT is not active after the restart (journalctl -u nmbd)"
say "nmbd active; web page: port 8080 (factory login admin/admin, a new password at the first login)"
