# shellcheck shell=bash
# shellcheck disable=SC2154 # tmp, img, good, SYSTEM_SH, cases, failed: set by qemu-selftest.sh
# The runner's process and lock cases of qemu-selftest.sh (RT-1043c), sourced by it: a SIGKILLed
# runner leaves the lock held by its orphan guest; TERM and HUP stop the guest and free the lock.
set -euo pipefail

# kill_case: the runner is SIGKILLed (no trap runs) while its guest hangs; the lock must stay held
# while that orphan guest lives, and be free once this test stops the guest by its PID.
kill_case() {
	local gp="$tmp/guest.kill" rpid gpid held=0
	cases=$((cases + 1))
	FAKE_MODE=hang FAKE_PID_OUT="$gp" "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 60 \
		--work "$tmp/sig-kill" >/dev/null 2>&1 &
	rpid=$!
	for _ in $(seq 50); do [ -s "$gp" ] && break; sleep 0.1; done
	gpid=$(cat -- "$gp" 2>/dev/null || true)
	kill -KILL "$rpid" 2>/dev/null || true
	wait "$rpid" 2>/dev/null || true
	# The runner's last 'sleep 1' child also inherited fd 9; after 3 s only the guest can hold it.
	sleep 3
	if [ -n "$gpid" ] && kill -0 "$gpid" 2>/dev/null && ! flock -n "$NMB_QEMU_LOCK" true; then held=1; fi
	[ -z "$gpid" ] || kill -KILL "$gpid" 2>/dev/null || true
	if [ -n "$gpid" ]; then
		for _ in $(seq 50); do kill -0 "$gpid" 2>/dev/null || break; sleep 0.1; done
	fi
	if [ "$held" -eq 1 ] && flock -w 5 "$NMB_QEMU_LOCK" true; then
		printf 'ok    system-kill-lock-held-by-guest\n'
	else
		failed=$((failed + 1))
		printf 'FAIL  system-kill-lock-held-by-guest: guest pid %s, held %s\n' "${gpid:-none}" "$held"
	fi
}

# signal_case SIG (TERM or HUP; INT is ignored by a background job of a script, so it cannot be sent
# this way): the runner gets SIG while its guest hangs; the guest PID must be gone and the
# lock free afterwards.
signal_case() {
	local gp="$tmp/guest.$1" rpid gpid
	cases=$((cases + 1))
	FAKE_MODE=hang FAKE_PID_OUT="$gp" "$SYSTEM_SH" --image "$img" --sha256 "$good" --timeout 60 \
		--work "$tmp/sig-$1" >/dev/null 2>&1 &
	rpid=$!
	for _ in $(seq 50); do [ -s "$gp" ] && break; sleep 0.1; done
	gpid=$(cat -- "$gp" 2>/dev/null || true)
	kill "-$1" "$rpid" 2>/dev/null || true
	# The runner has 15 s to stop its guest and end; after that the case fails.
	for _ in $(seq 150); do kill -0 "$rpid" 2>/dev/null || break; sleep 0.1; done
	if ! kill -0 "$rpid" 2>/dev/null && [ -n "$gpid" ] && ! kill -0 "$gpid" 2>/dev/null &&
		flock -n "$NMB_QEMU_LOCK" true; then
		wait "$rpid" 2>/dev/null || true
		printf 'ok    system-%s-stops-guest\n' "$1"
	else
		failed=$((failed + 1))
		printf 'FAIL  system-%s-stops-guest: guest pid %s alive or lock held\n' "$1" "${gpid:-none}"
		[ -z "$gpid" ] || kill -KILL "$gpid" 2>/dev/null || true
		kill -KILL "$rpid" 2>/dev/null || true
		wait "$rpid" 2>/dev/null || true
	fi
}
