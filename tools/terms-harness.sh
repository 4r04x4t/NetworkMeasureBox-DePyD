#!/usr/bin/env bash
# Runs tools/terms-harness (package TERMS) as root under the [Service] settings of
# packaging/systemd/nmb-ookla-install.service and nmb-ookla-withdraw.service, each as a
# transient unit, on the scratch root /var/lib/nmb-terms-harness (its daemon folder owned by
# uid 65534), which it removes afterwards. Nothing is installed; no request reaches Ookla.
# Usage: sudo tools/terms-harness.sh /path/to/terms-harness
set -euo pipefail
bin=$1
dir=$(dirname "$0")/../packaging/systemd
scratch=/var/lib/nmb-terms-harness
run=/run/nmb-terms-harness
[ "$(id -u)" = 0 ] || { echo "needs root" >&2; exit 2; }
rm -rf "$scratch"
install -d -o root -g root -m 0755 "$scratch"
install -d -o 65534 -g 65534 -m 0700 "$scratch/nmbd"
install -d -m 0755 "$run"
install -m 0755 "$bin" "$run/terms-harness"
if command -v selinuxenabled >/dev/null && selinuxenabled; then chcon -t bin_t "$run/terms-harness"; fi
rc=0
for step in install withdraw; do
	set --
	while IFS= read -r line; do
		case $line in
		'' | '#'* | '['* | Type=* | ExecStart=* | TimeoutStartSec=* | Description=* | After=* | Wants=*) ;;
		ReadWritePaths=*) set -- "$@" -p "ReadWritePaths=$scratch" ;;
		*) set -- "$@" -p "$line" ;;
		esac
	done <"$dir/nmb-ookla-$step.service"
	systemd-run --quiet --wait --pipe --collect "$@" "$run/terms-harness" "$step" || rc=1
done
rm -rf "$scratch" "$run"
exit $rc
