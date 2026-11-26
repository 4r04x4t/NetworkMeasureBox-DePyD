# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; krow, skey, gs, tries_ok: qemu-daemon.sh's
# The PC half of the memory steps, sourced by qemu-daemon.sh (split from it by package DIAG-1):
# system:rss (the daemon's own memory after 5 minutes, own_kb, DIAG-1 G2) and system:hour (--hour).
# own_kb is also the figure of system:status-hour (qemu-shour.sh).
set -euo pipefail
# DIAG-1 (G2): the bound of system:rss on own_kb (RssAnon + the Shmem that is not the binary's).
# Fresh measurements after 5 minutes on the malta guest (docs/briefs/DIAG-1.md section 6.2): int/2
# eda4c64 RssAnon 1,968 kB (RssShmem 4,412 kB, the binary 4,545 kB on tmpfs), M-04a's build 2,068 kB.
# The highest of them plus 1,024 kB (half the heap goal of 2 MiB at GOGC 50 that a collection may
# leave standing between two figures; the status-hour rule allows the whole goal over an hour),
# rounded up to 256 kB.
readonly RSS_OWN_MAX_KB=3328
# file systems whose pages count as Shmem (a binary there is not dropped from RAM)
readonly SHMEM_FS='tmpfs|ramfs|rootfs'
readonly RSS_WAIT_S=300
# seconds the rss step may take beyond RSS_WAIT_S (the reads, the binary's size, one status call
# with its tries), not taken from --timeout. 60 s was too little in DIAG-1 guest 7: a loaded PC
# slows the guest's clock, so its 300 s of sleep took longer on the PC's
readonly RSS_STEP_EXTRA_S=240
readonly HOUR_ROUNDS=12
readonly HOUR_SLACK_KB=256

# own_kb ANON SHMEM EXE_KB EXE_FS: the daemon's own resident memory, RssAnon and the Shmem that is
# not the binary's: on a file system of SHMEM_FS the binary's pages are Shmem, at most EXE_KB of
# it; elsewhere (the device's squashfs or overlay) they are RssFile and no Shmem is the binary's.
own_kb() {
	local exe=0
	[[ ! "$4" =~ ^($SHMEM_FS)$ ]] || exe=$3
	[ "$exe" -le "$2" ] || exe=$2
	echo $(($1 + $2 - exe))
}

step_rss5() {
	local rss data sys avail anon file shm exe fs own k
	# the guest's wait for this one command: the 5 minutes and the reads after them (DIAG-1: with
	# --timeout 300 the runner gave up on it before its rows came, the first guest run of DIAG-1)
	# shellcheck disable=SC2034 # read by guest (qemu-system.sh) through bash's dynamic scope
	local given=$timeout_s
	local timeout_s=$((RSS_WAIT_S + RSS_STEP_EXTRA_S))
	[ "$timeout_s" -ge "$given" ] || timeout_s=$given
	gs rss rss "$RSS_WAIT_S" || true
	rss=$(krow vmrss) data=$(krow vmdata) sys=$(skey 1 go_sys_kb) avail=$(krow memavail)
	anon=$(krow rssanon) file=$(krow rssfile) shm=$(krow rssshmem) exe=$(krow exe_kb) fs=$(krow exe_fs)
	printf 'nmbd after %s s: VmRSS %s kB, VmData %s kB, go_sys_kb %s, MemAvailable %s kB\n' \
		"$RSS_WAIT_S" "${rss:-none}" "${data:-none}" "${sys:-none}" "${avail:-none}"
	printf 'RssAnon %s kB, RssFile %s kB, RssShmem %s kB; the binary %s kB on %s\n' \
		"${anon:-none}" "${file:-none}" "${shm:-none}" "${exe:-none}" "${fs:-none}"
	for k in "$rss" "$data" "$anon" "$file" "$shm" "$exe"; do
		[[ "$k" =~ ^[0-9]+$ ]] || { echo 'a memory figure is missing'; return 1; }
	done
	[[ "$fs" =~ ^[a-z0-9]+$ ]] || { echo "no file system of the binary: '$fs'"; return 1; }
	own=$(own_kb "$anon" "$shm" "$exe" "$fs")
	echo "own memory (RssAnon + Shmem not the binary's): $own kB (at most $RSS_OWN_MAX_KB kB)"
	[ "$own" -le "$RSS_OWN_MAX_KB" ] || { echo "own memory $own kB over $RSS_OWN_MAX_KB kB"; return 1; }
}

step_hour() {
	local i rc rss first last bad=0
	gs hour hour "$HOUR_ROUNDS" || true
	for i in $(seq "$HOUR_ROUNDS"); do
		rc=$(krow "hour_rc_$i") rss=$(krow "rss_$i")
		echo "round $i: --status $rc, VmRSS ${rss:-none} kB, pid $(krow "pid_$i")"
		[ "$rc" = 0 ] || bad=1
		tries_ok "hour_$i" || bad=1
	done
	first=$(krow rss_1) last=$(krow "rss_$HOUR_ROUNDS")
	[ "$(sed -n 's/^NMB-K pid_[0-9]* //p' <<<"$out" | sort -u | grep -c .)" -eq 1 ] || { echo 'the PID changed'; bad=1; }
	{ [[ "$first" =~ ^[0-9]+$ ]] && [[ "$last" =~ ^[0-9]+$ ]] && [ "$last" -le $((first + HOUR_SLACK_KB)) ]; } ||
		{ echo "VmRSS ${first:-none} -> ${last:-none} kB (at most +$HOUR_SLACK_KB)"; bad=1; }
	return "$bad"
}
