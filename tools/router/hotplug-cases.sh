#!/bin/sh
# The hotplug-repair cases of brief RT-1043a3 9.6 (A3-R44, A3-R45), run by hotplug-selftest.sh
# inside a copy of the 22.03.7 rootfs (chroot in a user namespace, the rootfs's own busybox:
# hotplug-call, start-stop-daemon, flock, find, dd, hexdump). mount, umount and fsck.fat are
# recording stubs; /dev/sda1 is a FAT image file made on the PC. /proc is a plain folder of the
# copy: the cases write /proc/mounts and the /proc/PID/cmdline the remove hook reads. Prints PASS
# or FAIL per case.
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
	rm -rf /var/run/nmb-data /var/run/nmb-data.* /mnt/nmb-data "$REC" /proc/[0-9]*
	mkdir -m 0755 /mnt/nmb-data
	: >/proc/mounts
	echo normal >/test/mount.mode
	cp "/test/${1:-worker.orig}" /usr/libexec/nmb-data-worker
	chmod 0755 /usr/libexec/nmb-data-worker
	cp "/test/${2:-hook.orig}" /etc/hotplug.d/block/50-nmb-data
}

# plug IMAGE [MODE [DIRTYOFFSET]]: the stick IMAGE as /dev/sda1, fsck stub mode, then the add event.
plug() {
	plug_as sda1 "$@"
}

# plug_as DEVNAME IMAGE [MODE [DIRTYOFFSET]]
plug_as() {
	cp "/test/img/$2" "/dev/$1"
	echo "${3:-none}" >/test/fsck.mode
	echo "${4:-0}" >/test/dirty.off
	ACTION=add DEVNAME="$1" DEVTYPE=partition /sbin/hotplug-call block
}

# unplug DEVNAME: the remove event. The copy has no kernel /proc, so the cmdline the hook checks
# is written here for the pid the worker put into its pid file.
unplug() {
	wpid=$(cat "/var/run/nmb-data.$1.pid" 2>/dev/null || true)
	if [ -n "$wpid" ]; then
		mkdir -p "/proc/$wpid"
		printf '/bin/sh\000/usr/libexec/nmb-data-worker\000%s\000' "$1" >"/proc/$wpid/cmdline"
	fi
	ACTION=remove DEVNAME="$1" DEVTYPE=partition /sbin/hotplug-call block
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

# case_repair_log: the fsck.fat stub prints a file name of the stick; no file of the state folder
# may hold it, and the record is one line of fixed words.
case_repair_log() {
	case_repaired dirty16 37 || return 1
	! grep -rq 'PRIVATE-NAME' /var/run/nmb-data &&
		[ "$(wc -l </var/run/nmb-data/storage.repair.log)" = 1 ] &&
		grep -qE '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z sda1 fsck\.fat exit 1 errors-corrected$' /var/run/nmb-data/storage.repair.log
}

# case_not_repaired IMAGE MODE OFFSET [WORKER [SECONDS [HOOK]]]: not mounted, storage.dirty written.
case_not_repaired() {
	reset "${4:-}" "${6:-}"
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

# The hook returns long before the repair ends (the fsck.fat stub sleeps 30 s; the hook's own
# work, a dozen busybox calls under emulation, gets 10 s on a loaded PC); another event's hook
# runs while the slow repair still runs; remove ends both.
case_detached() {
	reset
	start=$(date +%s)
	plug dirty32 sleep 65
	end=$(date +%s)
	[ $((end - start)) -le 10 ] || return 1
	n=0
	until grep -q '^fsck ' "$REC" 2>/dev/null || [ "$n" -ge 20 ]; do
		sleep 1
		n=$((n + 1))
	done
	spid=$(sed -n 's/^fsck .* \([0-9]*\)$/\1/p' "$REC")
	ACTION=add INTERFACE=nmbtest0 /sbin/hotplug-call net >/dev/null 2>&1
	[ "$(tail -n 1 "$REC")" = net-event ] && [ -n "$spid" ] && kill -0 "$spid" 2>/dev/null || return 1
	dpid=$(cat "$PIDF")
	unplug sda1
	sleep 1
	! kill -0 "$spid" 2>/dev/null && ! kill -0 "$dpid" 2>/dev/null && ! mounted
}

case_one_worker() {
	reset
	plug dirty16 sleep 37
	ACTION=add DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	sleep 3
	n=$(fsck_calls)
	unplug sda1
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
	unplug sdb1
	mounted || return 1
	unplug sda1
	! mounted && grep -q '^umount -l /mnt/nmb-data$' "$REC" && [ ! -e /var/run/nmb-data/storage.present ]
}

# wait_mount_start: the mount stub was called (it then sleeps, by its mode).
wait_mount_start() {
	n=0
	until grep -q '^mount ' "$REC" 2>/dev/null || [ "$n" -ge 20 ]; do
		sleep 1
		n=$((n + 1))
	done
	grep -q '^mount ' "$REC"
}

# case_pulled_in_mount MODE [WORKER [HOOK]]: the stick is removed while the mount stub still runs
# (MODE before: it sleeps 8 s, then mounts; after: it mounts, then sleeps). Ten seconds later,
# longer than the stub lives, nothing is mounted, no worker is left and the place is free.
case_pulled_in_mount() {
	reset "${2:-}" "${3:-}"
	echo "$1" >/test/mount.mode
	plug clean16
	wait_mount_start || return 1
	ppid=$(cat "$PIDF")
	unplug sda1
	sleep 10
	! mounted && ! kill -0 "$ppid" 2>/dev/null && [ ! -e /var/run/nmb-data/storage.dev ] &&
		[ ! -e /var/run/nmb-data/storage.present ]
}

# case_mount_limit WORKER: a mount that takes longer (8 s) than the worker's limit (3 s in WORKER)
# is ended and reported; nothing is mounted. A worker that runs the mount in the foreground has
# no limit and no way to end it.
case_mount_limit() {
	reset "$1"
	echo before >/test/mount.mode
	plug clean16
	wait_mount_start || return 1
	wait_worker 30 && ! mounted && grep -q 'mount time limit of 3 s reached' /var/run/nmb-data/storage.dirty &&
		[ ! -e /var/run/nmb-data/storage.present ]
}

# case_second_stick [WORKER]: with sda1 mounted, a second NMB-DATA stick (dirty, so a worker that
# went on would call fsck.fat) is refused with its own line; nothing of the first one changes.
case_second_stick() {
	reset "${1:-}"
	plug clean16
	wait_worker 20 && mounted || return 1
	before=$(cat /var/run/nmb-data/storage.dev /var/run/nmb-data/storage.present "$REC" /proc/mounts)
	plug_as sdb1 dirty16 clear1 37
	n=0
	until [ -s /var/run/nmb-data/storage.refused ] || [ "$n" -ge 20 ]; do
		sleep 1
		n=$((n + 1))
	done
	sleep 2
	[ "$(cat /var/run/nmb-data/storage.refused)" = 'sdb1: the data stick place is in use' ] &&
		[ "$before" = "$(cat /var/run/nmb-data/storage.dev /var/run/nmb-data/storage.present "$REC" /proc/mounts)" ] &&
		[ ! -e /var/run/nmb-data/storage.dirty ] && [ ! -e /var/run/nmb-data/storage.repaired ] || return 1
	unplug sdb1
	[ ! -e /var/run/nmb-data/storage.refused ] && mounted && [ "$(cat /var/run/nmb-data/storage.dev)" = sda1 ]
}

# case_foreign_pid [HOOK [OTHERDEV]]: a pid file that names a live process which is not the
# worker of this stick: a process that got the number later, or (OTHERDEV) the worker of another
# stick in the real form of its command line, /bin/sh /usr/libexec/nmb-data-worker DEV. The
# remove hook must leave that process alone.
case_foreign_pid() {
	reset '' "${1:-}"
	sleep 30 &
	fpid=$!
	echo "$fpid" >"$PIDF"
	mkdir -p "/proc/$fpid"
	if [ -n "${2:-}" ]; then
		printf '/bin/sh\000/usr/libexec/nmb-data-worker\000%s\000' "$2" >"/proc/$fpid/cmdline"
	else
		printf 'sleep\00030\000' >"/proc/$fpid/cmdline"
	fi
	ACTION=remove DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	alive=0
	kill -0 "$fpid" 2>/dev/null && alive=1
	kill -KILL "$fpid" 2>/dev/null || true
	[ "$alive" = 1 ] && [ ! -e "$PIDF" ]
}

# case_whole_disk [HOOK]: an NMB-DATA volume without a partition table (DEVTYPE disk) is not
# taken: no worker, no fsck.fat, no mount within ten seconds.
case_whole_disk() {
	reset '' "${1:-}"
	cp /test/img/clean16 /dev/sda
	echo none >/test/fsck.mode
	ACTION=add DEVNAME=sda DEVTYPE=disk /sbin/hotplug-call block
	n=0
	until [ -e "$REC" ] || [ -e /var/run/nmb-data.sda.pid ] || [ "$n" -ge 10 ]; do
		sleep 1
		n=$((n + 1))
	done
	[ ! -e "$REC" ] && [ ! -e /var/run/nmb-data.sda.pid ] && [ ! -e /var/run/nmb-data/storage.dev ]
}

# case_late_mount [WORKER [HOOK]]: a mount that hangs and cannot be ended (the mount stub ignores
# the TERM, and the worker copy worker.nokill has no KILL: both stand for a mount stuck in the
# kernel). The stick is removed meanwhile, and the hook cannot signal the worker (no pid file, as
# when the worker has not written it yet). The mount completes eight seconds later, long after the
# hook has ended: the worker, still waiting for it, sees the stop note, undoes the mount itself
# and leaves no status line.
case_late_mount() {
	reset "${1:-worker.nokill}" "${2:-}"
	echo hang >/test/mount.mode
	plug clean16
	wait_mount_start || return 1
	lpid=$(cat "$PIDF")
	rm -f "$PIDF"
	ACTION=remove DEVNAME=sda1 DEVTYPE=partition /sbin/hotplug-call block
	kill -0 "$lpid" 2>/dev/null && ! mounted || return 1
	n=0
	while kill -0 "$lpid" 2>/dev/null && [ "$n" -lt 30 ]; do
		sleep 1
		n=$((n + 1))
	done
	! kill -0 "$lpid" 2>/dev/null && ! mounted && [ "$(tail -n 1 "$REC")" = 'umount /mnt/nmb-data' ] &&
		[ ! -e /var/run/nmb-data/storage.dev ] && [ ! -e /var/run/nmb-data/storage.present ]
}

# case_stale_mount DEV [WORKER]: a mount of sda1 that nobody holds the place for (it came through
# after everything of its stick had ended) lies on the mount point. The next stick DEV (another
# one, or the same name again) is not refused: the stale mount is undone first, then DEV is
# mounted and holds the place.
case_stale_mount() {
	reset "${2:-}"
	mkdir -p /mnt/nmb-data/nmb
	echo '/dev/sda1 /mnt/nmb-data vfat stale 0 0' >/proc/mounts
	plug_as "$1" clean16
	n=0
	until [ -s /var/run/nmb-data/storage.present ] || [ -s /var/run/nmb-data/storage.refused ] || [ "$n" -ge 20 ]; do
		sleep 1
		n=$((n + 1))
	done
	[ "$(sed -n 1p "$REC")" = 'umount /mnt/nmb-data' ] && grep -q "^mount -t vfat -o $OPTS /dev/$1 /mnt/nmb-data\$" "$REC" &&
		[ "$(cat /proc/mounts)" = "/dev/$1 /mnt/nmb-data vfat $OPTS 0 0" ] && [ "$(cat /var/run/nmb-data/storage.dev)" = "$1" ] &&
		[ "$(cat /var/run/nmb-data/storage.present)" = "$1" ] && [ ! -e /var/run/nmb-data/storage.refused ]
}

# case_lines_cleared [HOOK]: storage.dirty and storage.repaired name one stick; they go when that
# stick is removed, and not when another one is.
case_lines_cleared() {
	case_not_repaired dirty16 clear4 37 '' 20 "${1:-}" || return 1
	unplug sdb1
	[ -s /var/run/nmb-data/storage.dirty ] || return 1
	unplug sda1
	[ ! -e /var/run/nmb-data/storage.dirty ] && [ ! -e /var/run/nmb-data/storage.dev ] || return 1
	reset '' "${1:-}"
	plug dirty16 clear1 37
	wait_worker 20 && [ "$(cat /var/run/nmb-data/storage.repaired)" = sda1 ] || return 1
	unplug sdb1
	[ -s /var/run/nmb-data/storage.repaired ] || return 1
	unplug sda1
	[ ! -e /var/run/nmb-data/storage.repaired ]
}

# case_nmb_dir_wrong [WORKER]: the mount gives a root-owned nmb/ (the uid option did not work):
# unmounted again and reported.
case_nmb_dir_wrong() {
	reset "${1:-}"
	echo rootnmb >/test/mount.mode
	plug clean16
	wait_worker 20 && ! mounted && grep -q 'nmb/ is not uid 372 0700' /var/run/nmb-data/storage.dirty &&
		[ ! -e /var/run/nmb-data/storage.present ]
}

# mount_point_foreign [WORKER]: a 0755 mount point that belongs to uid 372, not root.
mount_point_foreign() {
	reset "${1:-}"
	chown 372:372 /mnt/nmb-data
	plug clean16
	wait_worker 20 && mounted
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
check repair-log-fixed-words-only case_repair_log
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
planted mount-point-not-root-refused mount_point_foreign
check plant-user0-removed-seen mount_point_foreign worker.nouser0
check nmb-dir-wrong-refused case_nmb_dir_wrong
planted plant-nmb-check-removed case_nmb_dir_wrong worker.nonmbcheck
check pulled-while-mount-sleeps case_pulled_in_mount before
check pulled-while-mount-returns case_pulled_in_mount after
check mount-time-limit case_mount_limit worker.mlimit3
planted plant-mount-foreground case_mount_limit worker.mlimit3fg
planted plant-mount-not-undone case_pulled_in_mount after worker.noundo hook.noumount
check second-stick-refused case_second_stick
planted plant-no-claim case_second_stick worker.noclaim
check remove-spares-foreign-pid case_foreign_pid
planted plant-no-cmdline-check case_foreign_pid hook.nocmdline
check remove-spares-the-worker-of-another-stick case_foreign_pid '' sdb1
planted plant-cmdline-of-any-device case_foreign_pid hook.anydev sdb1
check whole-disk-not-taken case_whole_disk
planted plant-devtype-check-removed case_whole_disk hook.nodevtype
check late-mount-undone-by-the-worker case_late_mount
planted plant-worker-ignores-stop-note case_late_mount worker.nokill.nonote
planted plant-hook-writes-no-stop-note case_late_mount worker.nokill hook.nonote
check stale-mount-undone-at-next-add-other-stick case_stale_mount sdb1
check stale-mount-undone-at-next-add-same-name case_stale_mount sda1
planted plant-stale-mount-kept case_stale_mount sdb1 worker.nostale
check status-lines-cleared-on-removal case_lines_cleared
planted plant-dirty-line-kept case_lines_cleared hook.nodirty
planted plant-repaired-line-kept case_lines_cleared hook.norepaired
planted plant-fat-type-inverted case_clean clean32 worker.fatinv
planted plant-umask-0022 case_clean clean16 worker.umask
planted plant-uid-missing case_clean clean16 worker.nouid
reset
rm -f /etc/hotplug.d/net/00-nmbtest-record
exit "$failed"
