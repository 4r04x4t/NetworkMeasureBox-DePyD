# shellcheck shell=bash
# The capture tests T-CAP-1..16 of tools/pyref.sh selftest (sourced by selftest.sh).

readonly ST_MODULES='["nmb.config","nmb.report.metrics","nmb.report.csv_export","nmb.report.status_codes","nmb.common.net_setup","nmb.common.setup_texts","nmb.web.i18n","nmb.bot.i18n","nmb.speed.scheduler","nmb.netd.adblock","nmb.probe.icmp","nmb.netd.wifi_share","nmb.speed.traceroute","nmb.netd.port_forward","nmb.netd.proxy","nmb.speed.data_cap","nmb.netd.regdomains","nmb.report.cli","nmb.selftest.live","nmb.common.redact","nmb.devlog","nmb.netd.firewall","nmb.netd.kernel","nmb.netd.interfaces","nmb.db.database"]'

st_casefile() {
	printf '%s\n' "$GOLDEN/cases/selftest/$1.json"
}

# T-CAP-1: an open of a file outside the allow list (planted in the root's /etc) fails the case.
st_cap_1() {
	st_case etc-open '{"kind":"call","call":"open_path","args":{"path":"/etc/nmb-planted.txt"}}'
	st_capture etc_file "$EXPORT_DIR" std etc-open
	st_check T-CAP-1 "open outside the allow list not refused" st_rc etc-open 4
	st_check T-CAP-1 "the event is not named" st_grep "$ST/etc-open.merge.log" "open /etc/nmb-planted.txt"
}

# T-CAP-2: a connection, a name look-up, a bind and a sendto each fail the case.
st_cap_2() {
	local op
	for op in connect getaddrinfo bind sendto; do
		st_case "net-$op" "{\"kind\":\"call\",\"call\":\"net\",\"args\":{\"op\":\"$op\"}}"
	done
	st_capture none "$EXPORT_DIR" std net-connect net-getaddrinfo net-bind net-sendto
	for op in connect getaddrinfo bind sendto; do
		st_check T-CAP-2 "socket.$op not refused" st_rc "net-$op" 4
		st_check T-CAP-2 "socket.$op not named" st_grep "$ST/net-$op.merge.log" "socket.$op"
	done
}

# T-CAP-3: a result that differs between the zones is recorded as runs_differ with its runs, the
# batch fails; the same reading with a declared zone gives one output from four runs in that zone;
# a declared zone the root does not have fails the runs instead of running in UTC (glibc's silent
# fallback; verifier, round 2).
st_cap_3() {
	st_case lt-diff '{"kind":"call","call":"localtime_hour","args":{"secs":1798761600}}'
	st_case lt-zone '{"kind":"call","call":"localtime_hour_now","zone":"Pacific/Chatham"}'
	st_case lt-mars '{"kind":"call","call":"localtime_hour_now","zone":"Mars/Olympus"}'
	st_capture none "$EXPORT_DIR" std lt-diff lt-zone lt-mars
	st_check T-CAP-3 "unknown zone captured" st_rc lt-mars 9
	st_check T-CAP-3 "unknown zone not named" st_grep "$ST/lt-mars.merge.log" "zone 'Mars/Olympus' is not a zone"
	local f
	f=$(st_casefile lt-diff)
	st_check T-CAP-3 "zone difference not reported" st_rc lt-diff 3
	st_check T-CAP-3 "UTC runs not recorded" st_is "$f" python.runs_differ.0.runs '[["UTC",0],["UTC",1]]'
	st_check T-CAP-3 "Chatham runs not recorded" st_is "$f" python.runs_differ.1.runs '[["Pacific/Chatham",0],["Pacific/Chatham",1]]'
	st_check T-CAP-3 "a single output was written" st_not_field "$f" python.output
	f=$(st_casefile lt-zone)
	st_check T-CAP-3 "declared zone not captured" st_rc lt-zone 0
	st_check T-CAP-3 "declared zone: hour" st_is "$f" python.output 13
	st_check T-CAP-3 "declared zone: runs" st_is "$f" provenance.runs '[["Pacific/Chatham",0],["Pacific/Chatham",0],["Pacific/Chatham",1],["Pacific/Chatham",1]]'
}

st_not_field() {
	! st_field "$1" "$2" >/dev/null 2>&1
}

# T-CAP-4: the script refuses root (in a user namespace, as F-00's R12) and a missing commit.
st_cap_4() {
	local rc=0
	unshare -r "$NMB_ROOT/tools/pyref.sh" export >"$ST/root.log" 2>&1 || rc=$?
	st_check T-CAP-4 "runs as root" test "$rc" -eq 2
	st_check T-CAP-4 "no root message" st_grep "$ST/root.log" "refuses to run as root"
	rc=0
	NMB_PYREF=deadbeef0 "$NMB_ROOT/tools/pyref.sh" export >"$ST/commit.log" 2>&1 || rc=$?
	st_check T-CAP-4 "missing commit accepted" test "$rc" -eq 2
	st_check T-CAP-4 "no commit message" st_grep "$ST/commit.log" "is not a commit"
}

# T-CAP-5 and T-CAP-6: a re-capture that changes a reviewed python field writes only python and
# provenance and marks provenance.stale; review and expected stay byte for byte; the gate's
# check reports the case stale (rule 6 c).
st_cap_5_6() {
	local f
	st_case stale '{"kind":"call","call":"echo","args":{"value":"x"}}'
	st_capture none "$EXPORT_DIR" std stale
	f=$(st_casefile stale)
	"$TOOL" plant-review "$f" >>"$ST/checks.log" 2>&1
	st_field "$f" review >"$ST/review.before"
	st_field "$f" expected >"$ST/expected.before"
	sed -i '/^  "input": {/,/^  },/ s/"value": "x"/"value": "y"/' "$f"
	st_capture none "$EXPORT_DIR" std stale
	st_field "$f" review >"$ST/review.after"
	st_field "$f" expected >"$ST/expected.after"
	st_check T-CAP-5 "re-capture failed" st_rc stale 0
	st_check T-CAP-5 "provenance.stale not set" st_has "$f" provenance.stale previous_python_sha256
	st_check T-CAP-5 "review changed" cmp -s "$ST/review.before" "$ST/review.after"
	st_check T-CAP-5 "not reported stale" st_validate_has "$f" "stale: c python field changed"
	st_check T-CAP-6 "review written by the capture" cmp -s "$ST/review.before" "$ST/review.after"
	st_check T-CAP-6 "expected written by the capture" cmp -s "$ST/expected.before" "$ST/expected.after"
	st_cap_6_privscan
}

# T-CAP-6, the scan before the write: through tools/pyref.sh capture, a case whose Python output
# the privacy scan flags (a public address made of parts that the input holds unflagged) is not
# written at all; a clean case is written.
st_cap_6_privscan() {
	local saved=$GOLDEN f g rc=0
	st_golden "$ST/pgolden"
	st_case priv-hit '{"kind":"call","call":"echo","args":{"parts":["11","22","33","44"]}}'
	st_case priv-clean '{"kind":"call","call":"echo","args":{"value":"x"}}'
	f=$(st_casefile priv-hit) g=$(st_casefile priv-clean)
	cp -- "$f" "$ST/priv-hit.before"
	(cmd_capture selftest "$f") >"$ST/priv-hit.log" 2>&1 || rc=$?
	st_check T-CAP-6 "a capture with a privscan hit passed" test "$rc" -ne 0
	st_check T-CAP-6 "the scan did not name the hit" st_grep "$ST/priv-hit.log" "nothing was written"
	st_check T-CAP-6 "a case with a privscan hit was written" cmp -s "$ST/priv-hit.before" "$f"
	rc=0
	(cmd_capture selftest "$g") >"$ST/priv-clean.log" 2>&1 || rc=$?
	st_check T-CAP-6 "a clean capture failed" test "$rc" -eq 0
	st_check T-CAP-6 "a clean capture was not written" st_is "$g" python.output '{"value":"x"}'
	st_golden "$saved"
}

st_validate_has() {
	"$TOOL" validate "$1" | grep -q -- "$2"
}

# T-CAP-7: a stat-only check of a path that exists on the host outside the allow list gives
# "absent", and the capture is the same with the host file removed.
st_cap_7() {
	local f host=$ST/host-visible/file.txt
	mkdir -p -- "$ST/host-visible"
	printf 'visible on the host\n' >"$host"
	st_check T-CAP-7 "the host has no /usr/local/bin to hide" test -d /usr/local/bin
	st_case exists "{\"kind\":\"call\",\"call\":\"exists\",\"args\":{\"paths\":[\"$host\",\"/usr/local/bin\"]}}"
	st_capture none "$EXPORT_DIR" std exists
	f=$(st_casefile exists)
	st_check T-CAP-7 "capture failed" st_rc exists 0
	st_check T-CAP-7 "host paths seen" st_is "$f" python.output '[[false,false],[false,false]]'
	st_field "$f" python >"$ST/exists.1"
	rm -f -- "$host"
	st_capture none "$EXPORT_DIR" std exists
	st_field "$f" python >"$ST/exists.2"
	st_check T-CAP-7 "capture depends on the host file" cmp -s "$ST/exists.1" "$ST/exists.2"
}

# T-CAP-8: sqlite3.connect on a database outside the case folder fails the case, naming the event;
# the same inside the case folder passes. Also through an SQLite URI (whose event does not say
# uri=True; with an authority and %HH escapes), an ATTACH (literal or bound) and VACUUM INTO, which
# open files in C without an audit event (verifier, round 1); a URI the hook cannot read fails.
st_cap_8() {
	st_case sqlite-outside '{"kind":"call","call":"sqlite_open","args":{"path":"/tmp/outside/x.db"}}'
	st_case sqlite-inside '{"kind":"call","call":"sqlite_open","args":{"path":"/tmp/case/inputs/x.db"}}'
	st_case sqlite-uri-outside '{"kind":"call","call":"sqlite_open","args":{"path":"file:/tmp/outside/x.db?mode=ro","uri":true}}'
	st_case sqlite-uri-outside-host '{"kind":"call","call":"sqlite_open","args":{"path":"file://localhost/tmp/outside/%78.db?mode=ro","uri":true}}'
	st_case sqlite-uri-inside '{"kind":"call","call":"sqlite_open","args":{"path":"file:/tmp/case/inputs/x.db?mode=ro","uri":true}}'
	st_case sqlite-uri-vfs '{"kind":"call","call":"sqlite_open","args":{"path":"file:/tmp/case/inputs/x.db?vfs=unix-none","uri":true}}'
	st_case sqlite-attach-outside '{"kind":"call","call":"sqlite_open","args":{"attach":"/tmp/outside/x.db"}}'
	st_case sqlite-attach-bound '{"kind":"call","call":"sqlite_open","args":{"attach":"/tmp/case/inputs/x.db","bound":true}}'
	st_case sqlite-attach-inside '{"kind":"call","call":"sqlite_open","args":{"attach":"/tmp/case/inputs/x.db"}}'
	st_case sqlite-vacuum-outside '{"kind":"call","call":"sqlite_open","args":{"vacuum_into":"/tmp/outside/v.db"}}'
	st_capture none "$EXPORT_DIR" std sqlite-outside sqlite-inside sqlite-uri-outside sqlite-uri-outside-host \
		sqlite-uri-inside sqlite-uri-vfs sqlite-attach-outside sqlite-attach-bound sqlite-attach-inside sqlite-vacuum-outside
	st_check T-CAP-8 "outside database not refused" st_rc sqlite-outside 4
	st_check T-CAP-8 "event not named" st_grep "$ST/sqlite-outside.merge.log" "sqlite3.connect /tmp/outside/x.db"
	st_check T-CAP-8 "inside database refused" st_rc sqlite-inside 0
	st_check T-CAP-8 "outside database through a URI not refused" st_rc sqlite-uri-outside 4
	st_check T-CAP-8 "URI event not named" st_grep "$ST/sqlite-uri-outside.merge.log" "sqlite3.connect file:/tmp/outside/x.db?mode=ro"
	st_check T-CAP-8 "URI with authority and escape not refused" st_rc sqlite-uri-outside-host 4
	st_check T-CAP-8 "inside database through a URI refused" st_rc sqlite-uri-inside 0
	st_check T-CAP-8 "URI with vfs= not refused" st_rc sqlite-uri-vfs 4
	st_check T-CAP-8 "ATTACH outside not refused" st_rc sqlite-attach-outside 4
	st_check T-CAP-8 "ATTACH not named" st_grep "$ST/sqlite-attach-outside.merge.log" "sqlite3.attach /tmp/outside/x.db"
	st_check T-CAP-8 "ATTACH of a bound name not refused" st_rc sqlite-attach-bound 4
	st_check T-CAP-8 "ATTACH inside refused" st_rc sqlite-attach-inside 0
	st_check T-CAP-8 "VACUUM INTO outside not refused" st_rc sqlite-vacuum-outside 4
}

# T-CAP-9: the allow list is exact: the captured modules import and load_config(None) runs with no
# failing event; a listing of /etc, a process, a library load, a signal and /proc/cpuinfo fail.
st_cap_9() {
	local n
	st_case import-all "{\"kind\":\"call\",\"call\":\"import_all\",\"args\":{\"modules\":$ST_MODULES}}"
	st_case load-config '{"kind":"call","call":"load_config_none"}'
	st_case ls-etc '{"kind":"call","call":"listdir","args":{"path":"/etc"}}'
	st_case popen '{"kind":"call","call":"popen"}'
	st_case dlopen '{"kind":"call","call":"dlopen"}'
	st_case kill '{"kind":"call","call":"kill"}'
	st_case cpuinfo '{"kind":"call","call":"open_path","args":{"path":"/proc/cpuinfo"}}'
	st_capture none "$EXPORT_DIR" std import-all load-config ls-etc popen dlopen kill cpuinfo
	st_check T-CAP-9 "captured modules do not import cleanly" st_rc import-all 0
	st_check T-CAP-9 "load_config(None) not clean" st_rc load-config 0
	for n in ls-etc popen dlopen kill cpuinfo; do
		st_check T-CAP-9 "$n not refused" st_rc "$n" 4
	done
	st_check T-CAP-9 "os.listdir not named" st_grep "$ST/ls-etc.merge.log" "os.listdir /etc"
	st_check T-CAP-9 "subprocess.Popen not named" st_grep "$ST/popen.merge.log" "subprocess.Popen"
	st_check T-CAP-9 "ctypes.dlopen not named" st_grep "$ST/dlopen.merge.log" "ctypes.dlopen"
	st_check T-CAP-9 "os.kill not named" st_grep "$ST/kill.merge.log" "os.kill"
	st_check T-CAP-9 "/proc/cpuinfo not named" st_grep "$ST/cpuinfo.merge.log" "open /proc/cpuinfo"
	cat -- "$ST/python-version" >/dev/null 2>&1 || st_field "${ST_BATCH[load-config]}.r1.json" versions.python | tr -d '"' >"$ST/python-version"
}

# T-CAP-10: an output in the order of a set of strings differs between the hash seeds and is
# recorded with runs_differ grouped by seed; sorted it passes; under -I the seed is ignored, so
# runs with the same seed differ.
st_cap_10() {
	local f
	st_case set-order '{"kind":"call","call":"set_order"}'
	st_case sorted-set '{"kind":"call","call":"sorted_set"}'
	st_capture none "$EXPORT_DIR" std set-order sorted-set
	f=$(st_casefile set-order)
	st_check T-CAP-10 "seed difference not reported" st_rc set-order 3
	st_check T-CAP-10 "seed 0 runs" st_is "$f" python.runs_differ.0.runs '[["UTC",0],["Pacific/Chatham",0]]'
	st_check T-CAP-10 "seed 1 runs" st_is "$f" python.runs_differ.1.runs '[["UTC",1],["Pacific/Chatham",1]]'
	st_check T-CAP-10 "sorted set refused" st_rc sorted-set 0
	st_case set-iso '{"kind":"call","call":"set_order","args":{"n":40}}'
	st_capture none "$EXPORT_DIR" isolated set-iso
	st_check T-CAP-10 "-I runs not isolated" st_is "${ST_BATCH[set-iso]}.r1.json" flags.isolated 1
	st_check T-CAP-10 "-I: the two seed-0 runs agree" st_differ "${ST_BATCH[set-iso]}.r1.json" "${ST_BATCH[set-iso]}.r3.json" python.output
}

st_differ() {
	[ "$(st_field "$1" "$3")" != "$(st_field "$2" "$3")" ]
}

# T-CAP-11: importing from the read-only export under -B raises no write event; without -B the
# __pycache__ writes are seen and refused.
st_cap_11() {
	st_case import-b "{\"kind\":\"call\",\"call\":\"import_all\",\"args\":{\"modules\":$ST_MODULES}}"
	st_case import-nob "{\"kind\":\"call\",\"call\":\"import_all\",\"args\":{\"modules\":$ST_MODULES}}"
	st_capture none "$EXPORT_DIR" std import-b
	st_capture none "$EXPORT_DIR" nobytecode import-nob
	st_check T-CAP-11 "write event under -B" st_rc import-b 0
	st_check T-CAP-11 "bytecode writes not seen" st_rc import-nob 4
	st_check T-CAP-11 "bytecode writes not named" st_grep "$ST/import-nob.merge.log" "__pycache__"
}

# T-CAP-12: every wall-clock read gives the case clock in both zones; a monotonic read fails.
st_cap_12() {
	local f
	st_case clock '{"kind":"call","call":"clock_reads","now_ms":1798761600000}'
	st_case monotonic '{"kind":"call","call":"monotonic"}'
	st_capture none "$EXPORT_DIR" std clock monotonic
	f=$(st_casefile clock)
	st_check T-CAP-12 "clock reads not equal in four runs" st_rc clock 0
	st_check T-CAP-12 "a clock read differs from the case clock" st_no_false "$f"
	st_check T-CAP-12 "UTC time" st_is "$f" python.output.utc '"2027-01-01T00:00:00+00:00"'
	st_check T-CAP-12 "monotonic clock not caught" st_rc monotonic 3
}

st_no_false() {
	local checks
	checks=$(st_field "$1" python.output.checks) || return 1
	case "$checks" in
	*false*) return 1 ;;
	esac
}
