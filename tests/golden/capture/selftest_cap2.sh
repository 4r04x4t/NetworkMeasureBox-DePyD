# shellcheck shell=bash
# The capture tests T-CAP-13..16 of tools/pyref.sh selftest (sourced by selftest.sh).

# T-CAP-13: one process per case: two capture orders give byte-identical case files, a module
# global set by one case is the default in the next, and the driver refuses a second argument.
st_cap_13() {
	local set='{"kind":"call","call":"global_set"}' get='{"kind":"call","call":"global_get"}'
	st_case g-a "$set"
	st_case g-b "$get"
	st_capture none "$EXPORT_DIR" std g-a g-b
	mkdir -p -- "$ST/order1"
	cp -- "$(st_casefile g-a)" "$(st_casefile g-b)" "$ST/order1/"
	st_case g-a "$set"
	st_case g-b "$get"
	st_capture none "$EXPORT_DIR" std g-b g-a
	st_check T-CAP-13 "case A failed" st_rc g-a 0
	st_check T-CAP-13 "case B saw A's global" st_is "$(st_casefile g-b)" python.output '"default"'
	st_check T-CAP-13 "order changed case A" cmp -s "$ST/order1/g-a.json" "$(st_casefile g-a)"
	st_check T-CAP-13 "order changed case B" cmp -s "$ST/order1/g-b.json" "$(st_casefile g-b)"
	st_case two-args '{"kind":"call","call":"echo","args":{"value":"x"}}'
	st_capture none "$EXPORT_DIR" extraarg two-args
	st_check T-CAP-13 "the driver ran with a second argument" st_rc two-args 9
	st_check T-CAP-13 "no refusal message" st_grep "${ST_BATCH[two-args]}.r1.err" "takes no argument"
	# A wrapper that leaves a detached process: the process is killed after the run and the run
	# fails (nothing of a run may outlive it, 5.3 point 3); the next case of the batch is unharmed.
	st_case detach '{"kind":"command","command":"planted-detach"}'
	st_case after-detach '{"kind":"call","call":"echo","args":{"value":"x"}}'
	st_capture none "$PLANTED" std detach after-detach
	st_check T-CAP-13 "a process that outlived its run passed" st_rc detach 9
	st_check T-CAP-13 "the leftover process not named" st_grep "$ST/detach.merge.log" "outlived it and was killed"
	st_check T-CAP-13 "the case after a leftover process failed" st_rc after-detach 0
}

# T-CAP-14: bin/ commands: a planted Python script run in-process and a planted shell wrapper's
# Python child that open a file outside the allow list fail; nmb-cli, nmb-report and
# nmb-factory-reset --help raise no event outside the allow list; a planted
# /etc/python3.13/sitecustomize.py makes the wrapper case fail as "child hook not loaded".
st_cap_14() {
	local c
	for c in nmb-cli nmb-report nmb-factory-reset planted-open planted-wrapper; do
		st_case "cmd-$c" "{\"kind\":\"command\",\"command\":\"$c\",\"argv\":[\"--help\"]}"
	done
	st_capture none "$PLANTED" std cmd-nmb-cli cmd-nmb-report cmd-nmb-factory-reset cmd-planted-open cmd-planted-wrapper
	for c in nmb-cli nmb-report nmb-factory-reset; do
		st_check T-CAP-14 "$c --help not clean" st_rc "cmd-$c" 0
		st_check T-CAP-14 "$c --help exit code" st_is "$(st_casefile "cmd-$c")" python.output.rc 0
	done
	st_check T-CAP-14 "child hook of nmb-factory-reset not loaded" st_is "${ST_BATCH[cmd-nmb-factory-reset]}.r1.json" child_hook true
	st_check T-CAP-14 "planted script not refused" st_rc cmd-planted-open 4
	st_check T-CAP-14 "planted script event" st_grep "$ST/cmd-planted-open.merge.log" "open /boot/planted.txt"
	st_check T-CAP-14 "planted wrapper child not refused" st_rc cmd-planted-wrapper 4
	st_check T-CAP-14 "planted wrapper event" st_grep "$ST/cmd-planted-wrapper.merge.log" "open /boot/planted.txt"
	st_cap_14_help
	st_cap_14_clock
	st_cap_14_folder
	st_case cmd-etc-site '{"kind":"command","command":"nmb-factory-reset","argv":["--help"]}'
	st_capture etc_site "$PLANTED" std cmd-etc-site
	st_check T-CAP-14 "unhooked child passed" st_rc cmd-etc-site 4
	st_check T-CAP-14 "not reported as child hook not loaded" st_grep "$ST/cmd-etc-site.merge.log" "child hook not loaded"
}

# The --help case of 3.8 as the reviewer writes it: properties, not argparse bytes; the planted
# review of a captured nmb-cli --help validates as "same" (verifier, round 2).
st_cap_14_help() {
	local f
	f=$(st_casefile cmd-nmb-cli)
	"$TOOL" plant-review "$f" >>"$ST/checks.log" 2>&1
	st_check T-CAP-14 "the --help property case does not validate" "$TOOL" validate "$f"
	st_check T-CAP-14 "--help expected not in properties" st_is "$f" expected.encoding '"properties"'
	st_check T-CAP-14 "--help property rc" st_is "$f" expected.output.rc 0
	st_check T-CAP-14 "--help property stdout" st_is "$f" expected.output.stdout '"text"'
	st_check T-CAP-14 "--help property case folder" st_is "$f" expected.output.case_folder_changed false
}

# The child of a wrapper runs on the case clock, also when the case clock is 0 (verifier, round 2:
# the child's hook read a declared now_ms 0 as "not given").
st_cap_14_clock() {
	st_case cmd-clock0 '{"kind":"command","command":"planted-clock","now_ms":0}'
	st_case cmd-clock '{"kind":"command","command":"planted-clock"}'
	st_capture none "$PLANTED" std cmd-clock0 cmd-clock
	st_check T-CAP-14 "child clock with now_ms 0 not captured" st_rc cmd-clock0 0
	st_check T-CAP-14 "child clock with now_ms 0" st_is "$(st_casefile cmd-clock0)" python.output.stdout '"0\n"'
	st_check T-CAP-14 "child clock by default" st_is "$(st_casefile cmd-clock)" python.output.stdout '"1798761600\n"'
}

# The case folder counts as changed by a new empty folder and by a mode change, not only by a
# file's bytes (verifier F-05a round 3, minor 8): the property case_folder_changed of 3.8.
st_cap_14_folder() {
	st_case cmd-mkdir '{"kind":"command","command":"planted-mkdir"}'
	st_capture none "$PLANTED" std cmd-mkdir
	st_check T-CAP-14 "folder and mode change case not captured" st_rc cmd-mkdir 0
	st_check T-CAP-14 "a new empty folder or a mode change not seen" st_is "$(st_casefile cmd-mkdir)" python.output.case_folder_changed '["empty-folder","home"]'
}

# T-CAP-15: a fixture database built twice has the same SHA-256 and leaves no -wal or -shm; the
# markers variant holds exactly the four marker keys and corrections with originals, the
# nomarkers variant none; a second open connection (busy checkpoint) and a dropped marker fail,
# naming the file and the key.
st_cap_15() {
	local v
	printf '%s\n' '{"markers": "both", "now_ms": 1798761600000, "rollup": false, "tables": {"speedtest": [{"ts": 1798760000000, "trigger": "schedule", "status": "ok", "engine": "cloudflare", "down_bps": 912000000, "up_bps": 91000000, "ping_us": 12000, "loss_pct": 0.0, "client_ip": "192.0.2.10"}]}}' >"$GOLDEN/inputs/selftest/two-rows.json"
	for v in markers-1:markers markers-2:markers nomarkers:nomarkers busy:markers:second_connection drop:markers:drop_marker; do
		IFS=: read -r name variant plant <<<"$v"
		st_case "db-$name" "{\"kind\":\"call\",\"call\":\"db_build\",\"file\":\"selftest/two-rows.json\",\"args\":{\"description\":\"selftest/two-rows.json\",\"variant\":\"$variant\",\"plant\":\"${plant:-}\"}}"
	done
	st_capture none "$EXPORT_DIR" std db-markers-1 db-markers-2 db-nomarkers db-busy db-drop
	local m1 m2 n
	m1=$(st_casefile db-markers-1) m2=$(st_casefile db-markers-2) n=$(st_casefile db-nomarkers)
	st_check T-CAP-15 "fixture builds differ between runs" st_rc db-markers-1 0
	st_check T-CAP-15 "two builds differ" test "$(st_field "$m1" python.output.sha256)" = "$(st_field "$m2" python.output.sha256)"
	st_check T-CAP-15 "exported file differs from its hash" st_file_hash "${ST_BATCH[db-markers-1]}.r1.files/two-rows.db" "$(st_field "$m1" python.output.sha256)"
	st_check T-CAP-15 "-wal or -shm left" st_no_wal "${ST_BATCH[db-markers-1]}.r1.files"
	st_check T-CAP-15 "marker keys" st_is "$m1" python.output.markers '["data_correction_2026_11_10","data_correction_2026_11_10b","data_correction_2026_11_10c","setup_backfill_2026_11_10"]'
	st_check T-CAP-15 "no corrections with originals" st_positive "$m1" python.output.corrections
	st_check T-CAP-15 "nomarkers holds markers" st_is "$n" python.output.markers '[]'
	st_check T-CAP-15 "nomarkers holds corrections" st_is "$n" python.output.corrections 0
	st_check T-CAP-15 "busy checkpoint not refused" st_has "$(st_casefile db-busy)" python.output.error "two-rows.db: wal_checkpoint(TRUNCATE) answered busy=1"
	st_check T-CAP-15 "dropped marker not named" st_has "$(st_casefile db-drop)" python.output.error "data_correction_2026_11_10c"
}

st_file_hash() {
	[ "\"$(sha256sum -- "$1" | cut -d' ' -f1)\"" = "$2" ]
}

st_no_wal() {
	[ -d "$1" ] && ! compgen -G "$1/*-wal" >/dev/null && ! compgen -G "$1/*-shm" >/dev/null
}

st_positive() {
	[ "$(st_field "$1" "$2")" -gt 0 ]
}

# st_sysfs_tree: a fake /sys/class/net with one wireless interface (so no ethtool call) whose
# queue files the kernel tuning writes, for the patch of kernel.SYSFS_NET (brief 3.9).
st_sysfs_tree() {
	local q=$GOLDEN/inputs/selftest/sysfs/net/wlan9
	mkdir -p -- "$q/queues/rx-0" "$q/queues/tx-0" "$q/wireless"
	printf '0\n' >"$q/queues/rx-0/rps_cpus"
	printf '0\n' >"$q/queues/rx-0/rps_flow_cnt"
	printf '0\n' >"$q/queues/tx-0/xps_cpus"
	printf 'planted\n' >"$q/wireless/phy"
}

# T-CAP-16, the mask written: through the patched kernel.SYSFS_NET the tuning writes mask ff into
# the fake tree's rps_cpus and xps_cpus with 8 CPUs, and the per-interface /proc/sys writes are
# recorded as declared sinks.
st_cap_16_tree() {
	local f
	f=$(st_casefile hf-tree)
	st_check T-CAP-16 "tuning with the fake tree failed" st_rc hf-tree 0
	st_check T-CAP-16 "mask ff not written to rps_cpus" st_is "$f" python.output.files.net/wlan9/queues/rx-0/rps_cpus '"ff\n"'
	st_check T-CAP-16 "mask ff not written to xps_cpus" st_is "$f" python.output.files.net/wlan9/queues/tx-0/xps_cpus '"ff\n"'
	st_check T-CAP-16 "rps_flow_cnt not written" st_is "$f" python.output.files.net/wlan9/queues/rx-0/rps_flow_cnt '"4096\n"'
	st_check T-CAP-16 "per-interface proc/sys write not recorded" st_has "$f" python.events '"arg":"/proc/sys/net/ipv4/conf/wlan9/arp_ignore"'
}

# T-CAP-16: host facts are the case's (default Pi 4 profile, or 8 CPUs), an undeclared os.sysconf
# name and the _socket bypass fail, the kernel tuning logs and writes mask ff with 8 CPUs, and the
# source search fails a planted os.statvfs until groups.tsv lists it.
st_cap_16() {
	st_case hf-default '{"kind":"call","call":"host_facts"}'
	st_case hf-8 '{"kind":"call","call":"host_facts","host":{"cpus":8}}'
	st_case hf-sysconf '{"kind":"call","call":"sysconf_undeclared"}'
	st_case hf-raw '{"kind":"call","call":"raw_hostname"}'
	st_case hf-tuning '{"kind":"call","call":"kernel_tuning","host":{"cpus":8},"sinks":{"writes":["/proc/sys/"]}}'
	st_sysfs_tree
	st_case hf-tree '{"kind":"call","call":"kernel_tuning","host":{"cpus":8},"sinks":{"writes":["/proc/sys/"]},"tree":"selftest/sysfs","patch":[{"module":"nmb.netd.kernel","name":"SYSFS_NET","path":"/tmp/case/inputs/selftest/sysfs/net"}]}'
	st_capture none "$EXPORT_DIR" std hf-default hf-8 hf-sysconf hf-raw hf-tuning hf-tree
	st_cap_16_tree
	local d e t
	d=$(st_casefile hf-default) e=$(st_casefile hf-8) t=$(st_casefile hf-tuning)
	st_check T-CAP-16 "default host facts" st_is "$d" python.output '{"affinity":[0,1,2,3],"cpu_count":4,"euid":1000,"gid":1000,"hostname":"nmb-test","loadavg":[0,0,0],"machine":"aarch64","node":"nmb-test","page_size":4096,"pid":4242,"ppid":1,"process_cpu_count":4,"release":"6.12.0-test","sysconf_nproc":4,"system":"Linux","uid":1000,"uname":["Linux","nmb-test","6.12.0-test","#1 SMP","aarch64"]}'
	st_check T-CAP-16 "8 CPUs" st_is "$e" python.output.cpu_count 8
	st_check T-CAP-16 "undeclared sysconf not refused" st_rc hf-sysconf 4
	st_check T-CAP-16 "undeclared sysconf not named" st_grep "$ST/hf-sysconf.merge.log" "host.sysconf SC_ARG_MAX"
	st_check T-CAP-16 "_socket bypass not refused" st_rc hf-raw 4
	st_check T-CAP-16 "_socket bypass not named" st_grep "$ST/hf-raw.merge.log" "socket.gethostname"
	st_check T-CAP-16 "tuning failed" st_rc hf-tuning 0
	st_check T-CAP-16 "mask ff not logged" st_has "$t" python.log "mask 0xff"
	st_check T-CAP-16 "proc/sys write not recorded" st_has "$t" python.events '"arg":"/proc/sys/net/core/default_qdisc","event":"open","outcome":"recorded"'
	st_cap_16_search
}

st_cap_16_search() {
	local rc=0 saved=$EXPORT_DIR batch_inprocess
	st_case planted-module '{"kind":"call","call":"import_planted"}'
	st_capture none "$PLANTED" std planted-module
	st_check T-CAP-16 "planted module not captured" st_rc planted-module 0
	batch_inprocess=$BATCH
	EXPORT_DIR=$PLANTED
	capture_search selftest 1 >"$ST/search1.log" 2>&1 || rc=$?
	st_check T-CAP-16 "planted os.statvfs passed the search" test "$rc" -eq 5
	st_cap_16_child_search
	printf '%s\n' "$(awk -F'\t' 'BEGIN{OFS="\t"} $1 == "selftest" {$9 = "nmb/_planted_hostfact.py:6:os.statvfs=planted by the self-test (T-CAP-16)"} {print}' "$GOLDEN/groups.tsv")" >"$GOLDEN/groups.tsv"
	rc=0
	capture_search selftest 1 >"$ST/search3.log" 2>&1 || rc=$?
	st_check T-CAP-16 "listed hit of the wrapper's child still fails" test "$rc" -eq 0
	rc=0
	BATCH=$batch_inprocess
	capture_search selftest 1 >"$ST/search2.log" 2>&1 || rc=$?
	EXPORT_DIR=$saved
	st_check T-CAP-16 "listed hit still fails" test "$rc" -eq 0
}

# The search covers the modules that the Python child of a bin/ wrapper imports (verifier F-05a
# round 3, blocking 1): the child of planted-child-import imports the planted module, its run
# lists that module and the search fails on its os.statvfs; a child that ends without running
# atexit (os._exit) wrote no module list, and its case fails.
st_cap_16_child_search() {
	local rc=0
	st_case child-module '{"kind":"command","command":"planted-child-import"}'
	st_case child-exit '{"kind":"command","command":"planted-exit"}'
	st_capture none "$PLANTED" std child-module child-exit
	st_check T-CAP-16 "wrapper child importing the planted module not captured" st_rc child-module 0
	st_check T-CAP-16 "the child's module not in the run's module list" st_has "${ST_BATCH[child-module]}.r1.json" modules "nmb/_planted_hostfact.py"
	capture_search selftest 1 >"$ST/search-child.log" 2>&1 || rc=$?
	st_check T-CAP-16 "planted os.statvfs in a wrapper's child passed the search" test "$rc" -eq 5
	st_check T-CAP-16 "the child's hit not in _search.tsv" st_grep "$GOLDEN/cases/selftest/_search.tsv" "nmb/_planted_hostfact.py"
	st_check T-CAP-16 "a child without its module list passed" st_rc child-exit 4
	st_check T-CAP-16 "the missing module list not named" st_grep "$ST/child-exit.merge.log" "without its module list"
}
