#!/usr/bin/env bash
# Runs tools/sysact-harness (read-only actions of nmb-sysact-apply) as root under the sandbox
# properties of packaging/systemd/nmb-sysact.service, as a transient unit. Nothing is installed.
# Usage: sudo tools/sysact-harness.sh /path/to/sysact-harness
set -euo pipefail
bin=$1
unit=$(dirname "$0")/../packaging/systemd/nmb-sysact.service
set --
while IFS= read -r line; do
	case $line in
	'' | '#'* | '['* | Type=* | ExecStart=* | StateDirectory* | TimeoutStartSec=*) ;;
	*) set -- "$@" -p "$line" ;;
	esac
done <"$unit"
exec systemd-run --quiet --wait --pipe --collect "$@" "$bin"
