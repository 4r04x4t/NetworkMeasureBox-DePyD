#!/usr/bin/env bash
# The workload the seccomp allow lists of the general build are traced from and tested with
# (package P-10a-1, brief P-10a B1). It drives tools/general/fullprobe (built with the tag
# nmbprobe) through everything the general nmbd does behind its filter:
#   the web page's password set (nmbd --web-password's client);
#   a daemon start on fresh folders; the probe to the four default targets every 500 ms across
#   a minute boundary; in a private namespace an outage (every target lost for more than 15 s)
#   and its end; the general web server with a login, its status, events, results and stream; the
#   status, outages and results clients; a person's iPerf3 speed test (download, then upload)
#   through the daemon when a server is given; the stop by SIGTERM;
#   a second start on the same folders (old markers read, a planted temporary file swept);
#   the password cleared (nmbd --web-password-clear's client).
# It makes its own folders below ROOT, uses made-up settings only and changes nothing outside
# ROOT but, in the mode netns, the addresses and two sysctl values of the private network
# namespace it was started in.
#
# The mode direct is the shipped nmbd itself behind its filter, in a private user, network and
# mount namespace with a made-up /etc (settings, resolv.conf, the made-up certificate authority
# as the system's, passwd) and its own empty /run and /var/lib:
#   the foreground LibreSpeed run (package M-17; nmbd --speedtest-direct since the flag split of
#   P-10a-2) against tools/general/lsfake, the server list and the backend by their names (two
#   DNS questions over UDP, HTTPS with TLS);
#   root's clients (P-10a-2): nmbd --status, --outages, --results, --speedtest,
#   --speedtest-cancel and --web-password as uid 0, each of which reads /etc/passwd whole,
#   finds the user nmbd and looks at /var/lib/nmbd and /run/nmbd without following a link. The
#   namespace maps uid 0 only, so the user nmbd (uid 372 in the made-up passwd) cannot own the
#   state folder: the password is refused with state_folder_not_of_nmbd and the clients find
#   no daemon; the calls are the ones of the path where the user is found (the same read, the
#   same open and fstat of the folder), and the clients' talk with a running daemon is the one
#   fullprobe's clients have in the modes netns and host (routerd.Status, Results, SpeedTest).
#
# Usage: seccomp-workload.sh MODE ROOT OUT FULLPROBE
#   MODE       netns  the caller runs this script inside "unshare --user --map-root-user --net":
#                     the four targets are put on lo, the outage is made by switching the
#                     namespace's ICMP echo answers off, an iperf3 server is started on lo
#              host   the machine's own network, nothing configured: the real targets, no
#                     forced outage; an iPerf3 test only when NMB_IPERF_HOST and NMB_IPERF_PORT
#                     name a running server
#              direct the caller runs this script inside "unshare --user --map-root-user --net
#                     --mount"; FULLPROBE is then the built nmbd, and NMB_LSFAKE the built
#                     tools/general/lsfake (for the machine itself, not for the traced target)
#   ROOT       an empty folder of the caller's (absolute path)
#   OUT        the folder for the logs (trace-NAME.log, run-NAME.out)
#   FULLPROBE  the built helper
# Environment:
#   NMB_TRACE         none (default) | qemu | strace: how each run of the helper is traced
#   NMB_QEMU          with qemu: the emulator (qemu-aarch64-static, ...)
#   NMB_RUN_SECONDS   the length of the long run (default 80: across a minute boundary and
#                     long enough for the outage); 5 to 3600
#   NMB_WEB_PORT      the daemon's web port (8080, fixed in the build)
# Exit: 0 when every part gave what it must, else 1 with the reason on stdout.
set -euo pipefail

readonly MODE=${1:?MODE} ROOT=${2:?ROOT} OUT=${3:?OUT} FULLPROBE=${4:?FULLPROBE}
readonly TRACE=${NMB_TRACE:-none} SECONDS_LONG=${NMB_RUN_SECONDS:-80} WEB_PORT=${NMB_WEB_PORT:-8080}
readonly TARGETS='1.1.1.1 8.8.8.8 9.9.9.9 185.222.222.222'
# the web page's password of this run: 24 hex digits from the kernel, made here and kept nowhere
WEB_PASSWORD=$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')
readonly WEB_PASSWORD
[ "${#WEB_PASSWORD}" -eq 24 ] || { echo 'seccomp-workload: no random bytes for the password'; exit 1; }
readonly OUTAGE_AT=12 OUTAGE_FOR=24
# TEST-NET-3 (RFC 5737): the address of the made-up LibreSpeed server, on lo of the namespace
readonly LS_ADDR=203.0.113.10
readonly DIRECT_ARG=${NMB_DIRECT_ARG:---speedtest-direct}
# the uid and gid of the user nmbd in the made-up passwd of the mode direct (the id
# packaging/sysusers.d/nmbd.conf asks for); not mapped in the namespace, so never an owner
readonly NMBD_ID=372

fail() {
	printf 'seccomp-workload: %s\n' "$*"
	exit 1
}

# DAEMON_UID is the uid the daemon's runs take where this script runs as (mapped) root: the
# general web server refuses uid 0 (server.New), so in the namespace modes each daemon run gets a
# nested user namespace of its own that maps the caller (root here) to this uid, in the same
# network namespace (package S-02w, verify B1). Its folders, made by root here, are its own
# there; root's password file is owned by the same uid, as fullprobe's places say.
readonly DAEMON_UID=1000

# as_daemon: the prefix of a daemon run (none when this script is not root).
as_daemon() {
	if [ "$(id -u)" = 0 ]; then
		printf '%s\n' unshare --user "--map-user=$DAEMON_UID" "--map-group=$DAEMON_UID" --
	fi
}

# traced NAME ARGS...: one run of the helper, traced as NMB_TRACE says; a run named daemon*
# runs as DAEMON_UID (as_daemon), outside the tracer, so the trace starts at the helper.
traced() {
	local name=$1
	local -a pre=()
	shift
	case "$name" in daemon*) mapfile -t pre < <(as_daemon) ;; esac
	case "$TRACE" in
	qemu) "${pre[@]}" "${NMB_QEMU:?}" -strace -D "$OUT/trace-$name.log" "$FULLPROBE" "$@" ;;
	strace) "${pre[@]}" strace -f -o "$OUT/trace-$name.log" "$FULLPROBE" "$@" ;;
	none) "${pre[@]}" "$FULLPROBE" "$@" ;;
	*) fail "unknown NMB_TRACE $TRACE" ;;
	esac
}

make_root() {
	if [ ! -d "$ROOT" ] || [ -n "$(ls -A -- "$ROOT")" ]; then fail "$ROOT is not an empty folder"; fi
	mkdir -m 0755 -- "$ROOT/run" "$ROOT/lib" "$ROOT/etc"
	mkdir -m 0750 -- "$ROOT/run/nmbd"
	mkdir -m 0750 -- "$ROOT/run/nmbd-db" # the history database (S-02x): the unit makes it, the daemon sets 0700
	mkdir -m 0700 -- "$ROOT/lib/nmbd-db"
	mkdir -m 0700 -- "$ROOT/lib/nmbd"
	chmod 0750 -- "$ROOT/run/nmbd"
	chmod 0700 -- "$ROOT/lib/nmbd"
}

# write_conf HOST PORT: the made-up settings; without a server only the web page is asked for.
write_conf() {
	{
		printf '[web]\nenabled = true\n'
		[ -z "$1" ] || printf '[data_cap]\nperiod = day\n[iperf]\ntarget_host = %s\ntarget_port = %s\nduration = 3\nparallel = 2\nauto_direction = both\n' "$1" "$2"
		# the person's run of the daemon is iPerf3's (M-04c: the general runner runs automated_engine,
		# whose default all would add LibreSpeed; its daemon trace needs lsfake and a name server here)
		[ -z "$1" ] || printf '[speedtest]\nautomated_engine = iperf3\n'
	} >"$ROOT/etc/nmb.conf"
	chmod 0600 -- "$ROOT/etc/nmb.conf"
}

netns_up() {
	local t
	echo '0 0' >/proc/sys/net/ipv4/ping_group_range
	ip link set lo up
	for t in $TARGETS; do ip addr add "$t/32" dev lo; done
	# the speed runner asks for the link of the default route: lo, in this namespace
	ip route add default dev lo
}

# The outage: the namespace stops answering echo requests, so every target is lost while the
# probe keeps sending; then it answers again.
netns_outage() {
	sleep "$OUTAGE_AT"
	echo 1 >/proc/sys/net/ipv4/icmp_echo_ignore_all
	sleep "$OUTAGE_FOR"
	echo 0 >/proc/sys/net/ipv4/icmp_echo_ignore_all
}

# web_client: the general web server (package S-02w) as a browser asks it: refused without a
# session, the login (root's password, set before), the shell, the session, the status, events,
# speed results and settings, one config.set, two seconds of the stream, the logout. In the namespace also one request to
# a target's address on lo: a local address that is not loopback, so the server looks up its
# interface in the kernel's address list (netlink RTM_GETLINK and RTM_GETADDR); lo is not in
# [web] trusted_interfaces, so the request is refused, which is what this run expects.
web_client() {
	local base="http://127.0.0.1:$WEB_PORT" jar="$OUT/web-cookies.txt" n=0 code path csrf
	until curl -s -o /dev/null --max-time 2 "$base/api/health"; do
		n=$((n + 1))
		[ "$n" -lt 150 ] || fail 'the web page did not answer on its port'
		sleep 0.2
	done
	code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$base/api/status")
	[ "$code" = 401 ] || fail "the status without a session gave $code, want 401"
	code=$(curl -s -o "$OUT/web-body.txt" -w '%{http_code}' --max-time 20 -c "$jar" -H "Origin: $base" \
		-H 'Content-Type: application/json' --data "{\"username\":\"admin\",\"password\":\"$WEB_PASSWORD\"}" "$base/api/auth/login")
	[ "$code" = 200 ] || fail "the login gave $code"
	csrf=$(sed -n 's/.*"csrf":"\([A-Za-z0-9_-]*\)".*/\1/p' "$OUT/web-body.txt")
	[ -n "$csrf" ] || fail 'the login gave no CSRF token'
	for path in / /api/auth/session /api/status /api/events /api/speed/results /api/config "/api/report/dossier?window=24h&lang=en" "/api/report/csv/ping?window=24h"; do
		code=$(curl -s --compressed -o "$OUT/web-body.txt" -w '%{http_code}' --max-time 5 -b "$jar" "$base$path")
		[ "$code" = 200 ] || fail "GET $path with the session gave $code"
	done
	# config.set with the password again: the web override file written in the state folder
	# (the value is the one the settings file has, so the run's speed test is unchanged)
	sleep 1.2
	code=$(curl -s -o "$OUT/web-body.txt" -w '%{http_code}' --max-time 20 -b "$jar" -H "Origin: $base" -H "X-NMB-CSRF: $csrf" \
		-H 'Content-Type: application/json' --data "{\"iperf_duration\":3,\"current_password\":\"$WEB_PASSWORD\"}" "$base/api/config")
	[ "$code" = 200 ] || { cat -- "$OUT/web-body.txt"; fail "config.set gave $code"; }
	curl -s -o /dev/null --max-time 2 -b "$jar" "$base/api/stream?topics=status,speed" || true
	if [ "$MODE" = netns ]; then
		code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "http://${TARGETS%% *}:$WEB_PORT/api/health") || true
		[ "$code" != 200 ] || fail 'a request on an interface that is not trusted was answered'
	fi
	code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 -b "$jar" -H "Origin: $base" -H "X-NMB-CSRF: $csrf" -X POST "$base/api/auth/logout")
	[ "$code" = 200 ] || [ "$code" = 204 ] || fail "the logout gave $code"
	rm -f -- "$jar" "$OUT/web-body.txt"
	echo 'seccomp-workload: web ok'
}

# need FILE TEXT...: every text is in the run's output.
need() {
	local file=$1 want
	shift
	for want in "$@"; do
		grep -qF -- "$want" "$file" || {
			tail -n 40 -- "$file"
			fail "no $want in $file"
		}
	done
}

long_run() {
	local speed=() pid rc=0 wpid opid=''
	[ -z "${IPERF_HOST:-}" ] || speed=(--speedtest)
	traced daemon1 --root "$ROOT" --seconds "$SECONDS_LONG" "${speed[@]}" >"$OUT/run-daemon1.out" 2>&1 &
	pid=$!
	web_client >"$OUT/run-web.out" 2>&1 &
	wpid=$!
	if [ "$MODE" = netns ]; then
		netns_outage &
		opid=$!
	fi
	wait "$pid" || rc=$?
	wait "$wpid" || {
		cat -- "$OUT/run-web.out"
		fail 'the web client failed'
	}
	[ -z "$opid" ] || wait "$opid"
	[ "$rc" -eq 0 ] || {
		tail -n 40 -- "$OUT/run-daemon1.out"
		fail "the long run exited $rc"
	}
	need "$OUT/run-daemon1.out" '"event":"probe_socket_open"' '"event":"status_listen_ok"' '"event":"component_stop"' \
		'fullprobe: status exit 0' 'fullprobe: outages exit 0' 'fullprobe: results exit 0' '"state":"ok"'
	[ -z "${IPERF_HOST:-}" ] || need "$OUT/run-daemon1.out" 'fullprobe: speedtest exit 0'
	grep -q '"stop":"clean"' -- "$ROOT/run/nmbd/run.json" || fail 'the long run left no clean run marker'
	[ -n "$(ls -A -- "$ROOT/lib/nmbd")" ] || fail 'the long run wrote nothing below its state folder'
	if [ "$MODE" = netns ]; then
		grep -q 'outage' -- "$OUT/run-daemon1.out" || fail 'the forced outage is not in the run'
	fi
}

second_run() {
	local rc=0
	: >"$ROOT/run/nmbd/.run.json.1.0123456789abcdef.tmp"
	traced daemon2 --root "$ROOT" --seconds 5 >"$OUT/run-daemon2.out" 2>&1 || rc=$?
	[ "$rc" -eq 0 ] || {
		tail -n 40 -- "$OUT/run-daemon2.out"
		fail "the second run exited $rc"
	}
	need "$OUT/run-daemon2.out" '"event":"component_stop"' 'fullprobe: status exit 0'
	[ ! -e "$ROOT/run/nmbd/.run.json.1.0123456789abcdef.tmp" ] || fail 'the planted temporary file was not swept'
}

# direct_run: the foreground LibreSpeed run of the shipped nmbd. Everything it reads below /etc
# is this namespace's own tmpfs; the machine's /etc is not touched and not visible.
direct_run() {
	local fpid n=0 rc=0
	mount -t tmpfs -o mode=0755 tmpfs /etc
	mkdir -m 0755 /etc/nmb /etc/ssl /etc/ssl/certs
	printf 'nameserver 127.0.0.1\n' >/etc/resolv.conf
	printf '127.0.0.1 localhost\n' >/etc/hosts
	printf '[speedtest]\nautomated_engine = librespeed\nlibrespeed_list_url = https://list.nmb-trace.example/servers.php\nlibrespeed_duration = 5\nlibrespeed_streams = 2\n' >/etc/nmb/nmb.conf
	chmod 0600 /etc/nmb/nmb.conf
	ip link set lo up
	ip addr add "$LS_ADDR/32" dev lo
	"${NMB_LSFAKE:?the built tools/general/lsfake}" --addr "$LS_ADDR" --ca /etc/ssl/certs/ca-certificates.crt >"$OUT/run-lsfake.out" 2>&1 &
	fpid=$!
	until grep -qx 'lsfake: ready' "$OUT/run-lsfake.out"; do
		n=$((n + 1))
		[ "$n" -lt 100 ] || fail "lsfake did not start: $(cat -- "$OUT/run-lsfake.out")"
		sleep 0.1
	done
	traced direct "$DIRECT_ARG" >"$OUT/run-direct.out" 2>&1 || rc=$?
	kill "$fpid" 2>/dev/null || true
	wait "$fpid" 2>/dev/null || true
	[ "$rc" -eq 0 ] || {
		cat -- "$OUT/run-direct.out"
		fail "the foreground LibreSpeed run exited $rc"
	}
	need "$OUT/run-direct.out" '"engine":"librespeed","measured":true' '"list_source":"fetched"'
}

# root_clients: root's commands of the shipped nmbd on the made-up passwd (see the file comment).
# Every one must have read the passwd and looked at the folder: the password set says why it
# was refused, and each client must end with 1 and not be ended by a signal or the filter.
root_clients() {
	local run rc
	mount -t tmpfs -o mode=0755 tmpfs /run
	mount -t tmpfs -o mode=0755 tmpfs /var/lib
	mkdir -m 0700 /var/lib/nmbd /var/lib/nmbd-db
	mkdir -m 0750 /run/nmbd /run/nmbd-db
	printf 'root:x:0:0:root:/root:/bin/sh\nnmbd:x:%s:%s:nmbd:/var/lib/nmbd:/usr/sbin/nologin\n' "$NMBD_ID" "$NMBD_ID" >/etc/passwd
	chmod 0644 /etc/passwd
	printf '%s\n' "$WEB_PASSWORD" | traced rootwebset --web-password >"$OUT/run-rootwebset.out" 2>&1 && rc=0 || rc=$?
	[ "$rc" -eq 1 ] || { cat -- "$OUT/run-rootwebset.out"; fail "root's --web-password exited $rc, want 1"; }
	need "$OUT/run-rootwebset.out" 'web-login: refused: state_folder_not_of_nmbd'
	[ ! -e /etc/nmb/web-login ] || fail "root's refused --web-password wrote the login file"
	for run in rootstatus:--status rootoutages:--outages rootresults:--results rootspeed:--speedtest rootcancel:--speedtest-cancel; do
		traced "${run%%:*}" "${run#*:}" >"$OUT/run-${run%%:*}.out" 2>&1 </dev/null && rc=0 || rc=$?
		[ "$rc" -eq 1 ] || { cat -- "$OUT/run-${run%%:*}.out"; fail "root's ${run#*:} without a daemon exited $rc, want 1"; }
		! grep -q 'refusing to start' -- "$OUT/run-${run%%:*}.out" || fail "root's ${run#*:} did not start: $(cat -- "$OUT/run-${run%%:*}.out")"
	done
	echo 'seccomp-workload: root clients ok'
}

main() {
	local spid='' port
	if [ "$MODE" = direct ]; then
		direct_run
		root_clients
		echo "seccomp-workload: ok (direct, trace $TRACE)"
		return 0
	fi
	[ "$MODE" = netns ] || [ "$MODE" = host ] || fail "unknown mode $MODE"
	make_root
	IPERF_HOST=${NMB_IPERF_HOST:-} IPERF_PORT=${NMB_IPERF_PORT:-}
	if [ "$MODE" = netns ]; then
		netns_up
		command -v iperf3 >/dev/null || fail 'the mode netns needs iperf3 (the partner of the speed test)'
		port=$((20000 + $$ % 30000))
		{ iperf3 -s -1 -B 127.0.0.1 -p "$port" --idle-timeout 300 && iperf3 -s -1 -B 127.0.0.1 -p "$port" --idle-timeout 60; } >/dev/null 2>&1 &
		spid=$!
		IPERF_HOST=127.0.0.1 IPERF_PORT=$port
	fi
	write_conf "$IPERF_HOST" "$IPERF_PORT"
	printf '%s\n' "$WEB_PASSWORD" | traced webset --root "$ROOT" --web-password >"$OUT/run-webset.out" 2>&1 || {
		cat -- "$OUT/run-webset.out"
		fail 'the password was not set'
	}
	need "$OUT/run-webset.out" 'web-login: set'
	long_run
	second_run
	traced webclear --root "$ROOT" --web-password-clear >"$OUT/run-webclear.out" 2>&1 || fail 'the password was not cleared'
	need "$OUT/run-webclear.out" 'web-login: cleared'
	[ ! -e "$ROOT/etc/web-login" ] || fail 'the login file is still there'
	if [ -n "$spid" ]; then
		pkill -P "$spid" 2>/dev/null || true
		kill "$spid" 2>/dev/null || true
		wait "$spid" 2>/dev/null || true
	fi
	echo "seccomp-workload: ok ($MODE, trace $TRACE, ${SECONDS_LONG}s)"
}

main
