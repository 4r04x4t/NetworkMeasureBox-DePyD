#!/bin/sh
# shellcheck disable=SC2015 # "a && pass || fail" lines
# nmb-cli-cases.sh (RTDONE): the cases of /usr/sbin/nmb, run inside the 22.03.7 rootfs by
# nmb-cli-selftest.sh with the rootfs's busybox. The run folder, the data store, nmb.conf, the
# init script, nmb-speedtest and nmbd are fakes under /test. Prints PASS/FAIL lines.
T=/test
export NMB_RUN_DIR=$T/run NMB_DATA_DIR=$T/data NMB_CONF=$T/nmb.conf NMB_INIT=$T/init
export NMB_SPEEDTEST=$T/speedtest NMB_NMBD=$T/nmbd NMB_MEMINFO=$T/meminfo
N=/usr/sbin/nmb
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }
mkdir -p "$T/run" "$T/data"
printf 'MemTotal:  24900 kB\nMemAvailable:  5300 kB\n' >"$T/meminfo"
printf '#!/bin/sh\necho "init $*" >>%s/calls\n' "$T" >"$T/init"
printf '#!/bin/sh\necho "speedtest $*" >>%s/calls\necho "{\\"code\\":\\"accepted\\"}"\n' "$T" >"$T/speedtest"
# shellcheck disable=SC2016 # the fake prints its own arguments and input
printf '#!/bin/sh\necho "nmbd $* $(cat)" >>%s/calls\n' "$T" >"$T/nmbd"
chmod 755 "$T/init" "$T/speedtest" "$T/nmbd"
echo '{"format":"nmb-run/1","boot":"510e8ee7","pid":5723,"started_ts":1796718342126}' >"$T/run/run.json"
printf '#nmb-probe-minutes/2\n1796718300 1.1.1.1 120 2 2 0 0 0 5628 6439 15401 7675 884 490\n1796718300 8.8.8.8 120 120 120 0 0 0 - - - - - -\n' >"$T/run/probe.txt"
printf '{"id":"a","code":"accepted","job":{"state":"done","outcome":"ok"}}\n' >"$T/run/speed.ans"
echo '{"format":1,"outages":[]}' >"$T/data/open_outages.json"
row() { printf '{"id":%s,"ts":%s000,"trigger":"manual","status":"%s",%s"raw_json":"{\\"status\\":\\"bogus\\"}","server_host":"speedtest.cesnet.cz","engine":"%s"}\n' "$@"; }
{
	row 100 1796717475 ok '"down_bps":178224,"up_bps":6160384,"ping_us":16398,' librespeed
	row 101 1796718244 error '"reason_code":"partial","down_bps":12224233,' librespeed
} >"$T/data/results.03.jsonl"
row 99 1796716956 error '"reason_code":"memory_low",' iperf3 >"$T/data/results.02.jsonl"
printf '#nmb-outages/1\n{"start_ts":1796226836934,"end_ts":1796226861434,"duration_ms":24500,"cause":"all_targets_lost","lost_timeout":196}\n' >"$T/data/outages-202612.txt"
printf '[iperf]\nduration = 3\n\n[speedtest]\nmixed_engines = librespeed\n\n[web]\nenabled = true\n' >"$T/nmb.conf"
chmod 644 "$T/nmb.conf"

out=$($N status 2>&1)
case "$out" in *'started:     2026-12-08 08:25 UTC'*'5300 kB'*'none open'*'1.1.1.1          120 2 6.4'*'8.8.8.8          120 120 -'*'"outcome":"ok"'*) pass status ;; *) fail status "$out" ;; esac

out=$($N results 2 2>&1)
case "$out" in *'100   2026-12-08 08:11 librespeed ok'*'0.18     6.16    16.4 speedtest.cesnet.cz'*'101   2026-12-08 08:24 librespeed error(partial)'*) pass results-newest ;; *) fail results-newest "$out" ;; esac
case "$out" in *' 99 '* | *bogus*) fail results-bound "$out" ;; *) pass results-bound ;; esac
out=$($N results 3 2>&1)
case "$out" in *'99    2026-12-08 08:02 iperf3     error(memory_low)'*) pass results-all-files ;; *) fail results-all-files "$out" ;; esac
for bad in 0 101 x -1 1x; do
	$N results "$bad" >/dev/null 2>&1
	[ $? -eq 2 ] && pass "results-refuses-$bad" || fail "results-refuses-$bad" "rc"
done

out=$($N outages 2>&1)
case "$out" in *'2026-12-02 15:53       0m24s all_targets_lost'*) pass outages ;; *) fail outages "$out" ;; esac
echo '{"format":1,"outages":[{"start_ts":1796720000000,"cause":"all_targets_lost"}]}' >"$T/data/open_outages.json"
out=$($N outages 2>&1)
case "$out" in 'OPEN since 2026-12-08 08:53 UTC'*) pass outages-open ;; *) fail outages-open "$out" ;; esac

# a link in the store is not followed; control characters are cut
ln -s /etc/shadow "$T/data/results.01.jsonl"
printf '{"id":102,"ts":1796718300000,"status":"ok","engine":"libre\033[2Jspeed"}\n' >>"$T/data/results.03.jsonl"
out=$($N results 5 2>&1)
case "$out" in *root:*) fail results-link "$out" ;; *) pass results-link ;; esac
printf '%s' "$out" | grep -q "$(printf '\033')" && fail results-control "$out" || pass results-control

: >"$T/calls"
$N speedtest run >/dev/null && grep -qx 'speedtest run' "$T/calls" && pass speedtest-run || fail speedtest-run "$(cat "$T/calls")"
$N speedtest stop >/dev/null && grep -qx 'speedtest stop' "$T/calls" && pass speedtest-stop || fail speedtest-stop "$(cat "$T/calls")"
$N speedtest now >/dev/null 2>&1
[ $? -eq 2 ] && pass speedtest-usage || fail speedtest-usage rc

out=$($N settings show 2>&1)
case "$out" in *'iperf.duration                   = 3'*'iperf.parallel                     (default)'*'speedtest.mixed_engines          = librespeed'*) pass show ;; *) fail show "$out" ;; esac

: >"$T/calls"
$N settings set iperf.duration 10 >/dev/null 2>&1 && grep -q '^duration = 10$' "$T/nmb.conf" && grep -q '^duration = 3$' "$T/nmb.conf.cli-bak" &&
	grep -qx 'init restart' "$T/calls" && pass set-existing || fail set-existing "$(cat "$T/nmb.conf")"
$N settings set iperf.parallel 2 >/dev/null 2>&1 && [ "$(sed -n '/^\[iperf\]/,/^\[/p' "$T/nmb.conf" | grep -c '^parallel = 2$')" = 1 ] && pass set-new-key || fail set-new-key "$(cat "$T/nmb.conf")"
$N settings set speedtest.librespeed_server 79 >/dev/null 2>&1 && [ "$(sed -n '/^\[speedtest\]/,/^\[/p' "$T/nmb.conf" | grep -c '^librespeed_server = 79$')" = 1 ] && pass set-second-section || fail set-second-section "$(cat "$T/nmb.conf")"
$N settings set speedtest.mixed_engines iperf3,librespeed >/dev/null 2>&1 && grep -q '^mixed_engines = iperf3,librespeed$' "$T/nmb.conf" && pass set-engines || fail set-engines "$(cat "$T/nmb.conf")"
case "$(ls -l "$T/nmb.conf")" in -rw-r--r--*) pass set-keeps-mode ;; *) fail set-keeps-mode "$(ls -l "$T/nmb.conf")" ;; esac
before=$(cat "$T/nmb.conf")
: >"$T/calls"
for bad in 'iperf.duration 2' 'iperf.duration 61' 'iperf.duration 03' 'iperf.auto_direction sideways' 'web.enabled yes' \
	'speedtest.mixed_engines cloudflare' 'speedtest.mixed_engines iperf3,,librespeed' 'speedtest.librespeed_server a;reboot' \
	'iperf.target_host 1.2.3.4' 'web.password x' 'speedtest.librespeed_server a,b'; do
	# shellcheck disable=SC2086 # the case is KEY VALUE
	$N settings set $bad >/dev/null 2>&1 && fail "set-refuses $bad" "accepted" || pass "set-refuses $bad"
done
$N settings set iperf.duration "$(printf '5\n[web]\nenabled = false')" >/dev/null 2>&1 && fail set-refuses-newline accepted || pass set-refuses-newline
[ "$(cat "$T/nmb.conf")" = "$before" ] && [ ! -s "$T/calls" ] && pass set-refused-unchanged || fail set-refused-unchanged "$(cat "$T/calls")"
ls "$T"/nmb.conf.cli-new.* >/dev/null 2>&1 && fail set-no-temp "left" || pass set-no-temp

: >"$T/calls"
printf 'secret pw\n' | $N web-password >/dev/null 2>&1 && [ "$(cat "$T/calls")" = "$(printf 'init stop\nnmbd --web-password secret pw\ninit start')" ] && pass web-password || fail web-password "$(cat "$T/calls")"
: >"$T/calls"
printf '\n' | $N web-password >/dev/null 2>&1 && fail web-password-empty accepted || { [ ! -s "$T/calls" ] && pass web-password-empty || fail web-password-empty "$(cat "$T/calls")"; }

$N help | grep -q 'nmb settings set KEY VALUE' && pass help || fail help "no text"
$N nonsense >/dev/null 2>&1
[ $? -eq 2 ] && pass usage || fail usage rc
