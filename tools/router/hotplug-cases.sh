#!/bin/sh
# The hotplug-repair cases of brief RT-1043a3 9.6 (A3-R44, A3-R45), run by hotplug-selftest.sh
# inside a copy of the 22.03.7 rootfs (chroot in a user namespace, the rootfs's own busybox:
# hotplug-call, start-stop-daemon, flock, find, dd, hexdump). mount, umount and fsck.fat are
# recording stubs; /dev/sda1 is a FAT image file made on the PC. Prints PASS or FAIL per case.
# shellcheck shell=sh disable=SC2317,SC3040 # the case functions are called through check and planted
# busybox ash has pipefail
set -euo pipefail

readonly OPTS='uid=372,gid=372,umask=0077,noexec,nosuid,nodev,noatime,codepage=437,iocharset=iso8859-1,shortname=mixed,errors=remount-ro'
readonly REC=/test/rec.order
readonly PIDF=/var/run/nmb-data.sda1.pid
failed=0

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}

# reset [WORKER]: a fresh state with the original worker (or a planted one).
reset() {
	for f in /var/run/nmb-data.*.pid; do
		if [ -f "$f" ]; then kill -KILL "$(cat "$f")" 2>/dev/null || true; fi
	done
	killall sleep 2>/dev/null || true
	sleep 1
	rm -rf /var/run/nmb-data /var/run/nmb-data.* /mnt/nmb-data "$REC"
	mkdir -m 0755 /mnt/nmb-data
	: >/proc/mounts
	cp "/test/${1:-worker.orig}" /usr/libexec/nmb-data-worker
	chmod 0755 /usr/libexec/nmb-data-worker
}

# plug IMAGE [MODE [DIRTYOFFSET]]: the stick IMAGE as /dev/sda1, fsck stub mode, then the add event.
plug() {
	cp "/test/img/$1" /dev/sda1
	echo "${2:-none}" >/test/fsck.mode
	echo "${3:-0}" >/test/dirty.off
	ACTION=add DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
}

# wait_worker SECONDS: true when the worker of sda1 is gone within SECONDS.
wait_worker() {
	n=0
	until [ -s "$PIDF" ] || [ "$n" -ge 5 ]; do
		sleep 1
		n=$((n + 1))
	done
	pid=$(cat "$PIDF" 2>/dev/null)
	[ -n "$pid" ] || return 0
	n=0
	while kill -0 "$pid" 2>/dev/null && [ "$n" -lt "$1" ]; do
		sleep 1
		n=$((n + 1))
	done
	! kill -0 "$pid" 2>/dev/null
}

mounted() { grep -q '^/dev/sda1 /mnt/nmb-data ' /proc/mounts; }
fsck_calls() { grep -c '^fsck ' "$REC" 2>/dev/null || true; }
mount_line_ok() { grep -qx "mount -t vfat -o $OPTS /dev/sda1 /mnt/nmb-data" "$REC"; }

# case_clean IMAGE [WORKER]: mounted with the exact options, fsck.fat not called.
case_clean() {
	reset "${2:-}"
	plug "$1"
	wait_worker 20 && mounted && mount_line_ok && [ "$(fsck_calls)" = 0 ] && [ -f /var/run/nmb-data/storage.present ]
}

# repaired NAME IMAGE OFFSET: fsck.fat first, then mounted, repair record written.
case_repaired() {
	reset
	plug "$1" clear1 "$2"
	wait_worker 20 && mounted && [ "$(head -n 1 "$REC" | cut -d' ' -f1)" = fsck ] &&
		grep -q 'fsck.fat exit 1' /var/run/nmb-data/storage.repair.log && [ -f /var/run/nmb-data/storage.repaired ]
}

# refused IMAGE MODE OFFSET: not mounted, storage.dirty written.
case_not_repaired() {
	reset "${4:-}"
	plug "$1" "$2" "$3"
	wait_worker "${5:-20}" && ! mounted && [ -f /var/run/nmb-data/storage.dirty ]
}

check() {
	name=$1
	shift
	if "$@"; then pass "$name"; else fail "$name" "outcome differs (record: $(tr '\n' ';' <"$REC" 2>/dev/null))"; fi
}

# planted CASE...: the case must fail with the planted worker or mount point.
planted() {
	name=$1
	shift
	if "$@"; then fail "$name" 'the plant was not caught'; else pass "$name"; fi
}

# case_limit: a fsck.fat that never ends is gone within the limit (3 s here) + 6 s of its start.
case_limit() {
	reset worker.limit3
	plug dirty16 sleep 37
	n=0
	until grep -q '^fsck ' "$REC" 2>/dev/null || [ "$n" -ge 10 ]; do
		sleep 1
		n=$((n + 1))
	done
	start=$(date +%s)
	spid=$(sed -n 's/^fsck .* \([0-9]*\)$/\1/p' "$REC")
	[ -n "$spid" ] || return 1
	n=0
	while kill -0 "$spid" 2>/dev/null && [ "$n" -lt 20 ]; do
		sleep 1
		n=$((n + 1))
	done
	end=$(date +%s)
	wait_worker 20 && ! kill -0 "$spid" 2>/dev/null && [ $((end - start)) -le 9 ] && ! mounted &&
		grep -q 'time limit' /var/run/nmb-data/storage.dirty
}

# case_fast: with a 30 s limit, a fsck.fat that ends at once must not make the worker wait the
# limit (emulation makes each busybox call slow, so the bound is 20 s, not 3 s).
case_fast() {
	reset worker.limit30
	start=$(date +%s)
	plug dirty16 clear0 37
	wait_worker 40
	end=$(date +%s)
	[ $((end - start)) -lt 20 ] && mounted
}

# hook returns at once; another event's hook runs while the slow repair still runs; remove kills both.
case_detached() {
	reset
	start=$(date +%s)
	plug dirty32 sleep 65
	end=$(date +%s)
	[ $((end - start)) -le 5 ] || return 1
	n=0
	until grep -q '^fsck ' "$REC" 2>/dev/null || [ "$n" -ge 10 ]; do
		sleep 1
		n=$((n + 1))
	done
	spid=$(sed -n 's/^fsck .* \([0-9]*\)$/\1/p' "$REC")
	ACTION=add INTERFACE=nmbtest0 /sbin/hotplug-call net >/dev/null 2>&1
	[ "$(tail -n 1 "$REC")" = net-event ] && [ -n "$spid" ] && kill -0 "$spid" 2>/dev/null || return 1
	wpid=$(cat "$PIDF")
	ACTION=remove DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	sleep 1
	! kill -0 "$spid" 2>/dev/null && ! kill -0 "$wpid" 2>/dev/null && ! mounted
}

case_one_worker() {
	reset
	plug dirty16 sleep 37
	ACTION=add DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	sleep 3
	n=$(fsck_calls)
	ACTION=remove DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	[ "$n" = 1 ]
}

case_ignored() {
	reset
	plug "$1"
	sleep 1
	[ ! -e "$PIDF" ] && ! mounted && [ ! -e "$REC" ]
}

case_remove_mounted() {
	reset
	plug clean16
	wait_worker 20 && mounted || return 1
	ACTION=remove DEVNAME=sdb1 DEVTYPE=partition /sbin/hotplug-call block
	mounted || return 1
	ACTION=remove DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	! mounted && grep -q '^umount -l /mnt/nmb-data$' "$REC" && [ ! -e /var/run/nmb-data/storage.present ]
}

mount_point_link() {
	reset
	rmdir /mnt/nmb-data
	mkdir -p /tmp/elsewhere
	ln -s /tmp/elsewhere /mnt/nmb-data
	plug clean16
	wait_worker 20 && mounted
}

mount_point_open() {
	reset
	chmod 0777 /mnt/nmb-data
	plug clean16
	wait_worker 20 && mounted
}

printf 'net hook: '
echo 'echo net-event >>/test/rec.order' >/etc/hotplug.d/net/00-nmbtest-record && echo installed
check clean-fat16 case_clean clean16
check clean-fat32 case_clean clean32
check dirty-fat16-repaired case_repaired dirty16 37
check dirty-fat32-repaired case_repaired dirty32 65
check repair-exit-4 case_not_repaired dirty16 clear4 37
check repair-bit-still-set case_not_repaired dirty16 keep0 37
check repair-time-limit case_limit
check repair-fast-no-wait case_fast
check other-label case_ignored other
check not-fat case_ignored notfat
check hook-detached-and-remove case_detached
check one-worker case_one_worker
check remove-unmounts-only-its-device case_remove_mounted
planted mount-point-link-refused mount_point_link
planted mount-point-0777-refused mount_point_open
planted plant-fat-type-inverted case_clean clean32 worker.fatinv
planted plant-umask-0022 case_clean clean16 worker.umask
planted plant-uid-missing case_clean clean16 worker.nouid
reset
rm -f /etc/hotplug.d/net/00-nmbtest-record
exit "$failed"
