# shellcheck shell=bash
# tools/pyref.sh selftest (sourced by tools/pyref.sh): the harness tests T-CAP-1..16 and
# T-DIFF-1..9 of brief F-05 section 8, on planted cases in a golden folder of their own under
# build/pyref/selftest/ (never the committed cases), in the Debian 13 root. Writes
# tests/golden/PYREF_SELFTEST.tsv: one line per test and the facts of the run, with the hash of
# the harness files it tested; T-CASE-5 checks that file in every gate.

declare -gA ST_RESULT=()
declare -gA ST_RC=()
ST_ORDER=()

# st_fail TEST MESSAGE: the test failed (a later pass does not undo it).
st_fail() {
	ST_RESULT[$1]=fail
	printf 'FAIL %s: %s\n' "$1" "$2"
}

# st_check TEST MESSAGE COMMAND...: run the command; a false result fails the test.
st_check() {
	local test=$1 msg=$2
	shift 2
	[ -n "${ST_RESULT[$test]:-}" ] || {
		ST_RESULT[$test]=pass
		ST_ORDER+=("$test")
	}
	if ! "$@" >>"$ST/checks.log" 2>&1; then
		st_fail "$test" "$msg"
	fi
}

# st_field FILE PATH: the canonical value at a path of a JSON file.
st_field() {
	"$TOOL" field "$1" "$2"
}

# st_is FILE PATH VALUE: the value at the path is exactly VALUE (canonical JSON).
st_is() {
	local got
	got=$(st_field "$1" "$2") || return 1
	[ "$got" = "$3" ] || {
		printf '%s %s: got %s, want %s\n' "$1" "$2" "$got" "$3"
		return 1
	}
}

# st_has FILE PATH TEXT: the value at the path contains TEXT.
st_has() {
	local got
	got=$(st_field "$1" "$2") || return 1
	case "$got" in
	*"$3"*) return 0 ;;
	esac
	printf '%s %s: %s does not contain %s\n' "$1" "$2" "$got" "$3"
	return 1
}

st_rc() {
	[ "${ST_RC[$1]:-x}" = "$2" ] || {
		printf 'case %s: merge exit %s, want %s\n' "$1" "${ST_RC[$1]:-none}" "$2"
		return 1
	}
}

st_grep() {
	grep -q -- "$2" "$1" || {
		printf '%s does not mention %s\n' "$1" "$2"
		return 1
	}
}

# st_golden DIR: a planted golden folder with the real groups.tsv.
st_golden() {
	rm -rf -- "$1"
	mkdir -p -- "$1/cases/selftest" "$1/inputs/selftest"
	cp -- "$NMB_ROOT/tests/golden/groups.tsv" "$1/groups.tsv"
	GOLDEN=$1
	export NMB_GOLDEN_DIR=$1
}

# st_case NAME INPUT-JSON: an open planted case of group selftest.
st_case() {
	printf '%s\n' "$2" >"$ST/src-$1.json"
	"$TOOL" new-case selftest "$1" "$ST/src-$1.json" "$GOLDEN/cases/selftest/$1.json"
}

# st_capture OPTS EXPORT FLAGS NAME...: capture the planted cases in one batch; ST_RC[NAME] is the
# exit code of the merge (0 captured, 3 runs differ, 4 not hermetic), RUNS_<n> their run files.
st_capture() {
	local opts=$1 export=$2 flags=$3 name i=0
	shift 3
	batch_new
	for name in "$@"; do
		i=$((i + 1))
		"$TOOL" case-input "$GOLDEN/cases/selftest/$name.json" "$BATCH/c$i.input.json"
		batch_stage "c$i" "$BATCH/c$i.input.json" selftest
		st_outside "$name" "c$i"
		batch_runs "c$i" "$BATCH/c$i.input.json" "$flags"
	done
	batch_run "$opts" "$export" >>"$ST/checks.log" 2>&1 || true
	i=0
	for name in "$@"; do
		i=$((i + 1))
		ST_RC[$name]=0
		st_merge "$name" "c$i" >"$ST/$name.merge.log" 2>&1 || ST_RC[$name]=$?
		ST_BATCH[$name]=$BATCH/out/c$i
	done
}

declare -gA ST_BATCH=()

st_merge() {
	local name=$1 dir=$2 n
	for n in 1 2 3 4; do
		run_ok "$dir.r$n" || return 9
	done
	"$TOOL" merge "$GOLDEN/cases/selftest/$name.json" "$(provenance_file default)" "$BATCH/out/$dir".r{1,2,3,4}.json
}

# st_outside NAME DIR: a T-CAP-8 case named sqlite-*outside* gets the planted file at
# /tmp/outside/x.db, any other sqlite-* case the same file inside its folder (inputs/x.db).
st_outside() {
	case "$1" in
	sqlite-*outside*)
		mkdir -p -- "$BATCH/in/$2/.outside"
		cp -- "$ST/planted.db" "$BATCH/in/$2/.outside/x.db"
		;;
	sqlite-*)
		mkdir -p -- "$BATCH/in/$2/inputs"
		cp -- "$ST/planted.db" "$BATCH/in/$2/inputs/x.db"
		;;
	esac
}

st_setup() {
	capture_setup
	export NMB_PYREF_SELFTEST=1
	ST=$PYREF_DIR/selftest
	rm -rf -- "$PYREF_DIR"/batch.*
	rm -rf -- "$ST"
	mkdir -p -- "$ST"
	st_golden "$ST/golden"
	st_planted_export
	# sqlite3.connect reads nothing, so any file serves as the planted database of T-CAP-8
	printf 'planted database of the self-test\n' >"$ST/planted.db"
}

# st_planted_export: a copy of the export with the planted files of T-CAP-14 and T-CAP-16.
st_planted_export() {
	PLANTED=$ST/export-planted
	cp -al -- "$EXPORT_DIR" "$PLANTED"
	printf '#!/usr/bin/env python3\n"""Planted by the self-test (T-CAP-14)."""\nopen("/boot/planted.txt")\n' >"$PLANTED/bin/planted-open"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-14).\nexec /usr/bin/python3 -c "open(\\"/boot/planted.txt\\")"\n' >"$PLANTED/bin/planted-wrapper"
	printf '"""Planted by the self-test (T-CAP-16)."""\nimport os\n\n\ndef free_bytes(path):\n    return os.statvfs(path).f_bavail\n' >"$PLANTED/nmb/_planted_hostfact.py"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-13): a detached process outlives the run.\n/usr/bin/python3 -c pass\nsleep 30 </dev/null >/dev/null 2>&1 &\nexit 0\n' >"$PLANTED/bin/planted-detach"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-14): the clock of the Python child.\nexec /usr/bin/python3 -c "import time; print(int(time.time()))"\n' >"$PLANTED/bin/planted-clock"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-16): the Python child imports the planted module.\nPYTHONPATH=/ref exec /usr/bin/python3 -c "import nmb._planted_hostfact"\n' >"$PLANTED/bin/planted-child-import"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-16): the Python child ends without running atexit.\nexec /usr/bin/python3 -c "import os; os._exit(0)"\n' >"$PLANTED/bin/planted-exit"
	printf '#!/bin/sh\n# Planted by the self-test (T-CAP-14): a new empty folder and a mode change in the case folder.\nmkdir empty-folder\nchmod 700 home\nexec /usr/bin/python3 -c pass\n' >"$PLANTED/bin/planted-mkdir"
	chmod 755 "$PLANTED/bin/planted-open" "$PLANTED/bin/planted-wrapper" "$PLANTED/bin/planted-detach" "$PLANTED/bin/planted-clock" \
		"$PLANTED/bin/planted-child-import" "$PLANTED/bin/planted-exit" "$PLANTED/bin/planted-mkdir"
}

cmd_selftest() {
	st_setup
	# shellcheck source=tests/golden/capture/selftest_cap.sh
	. "$CAP_DIR/selftest_cap.sh"
	# shellcheck source=tests/golden/capture/selftest_cap2.sh
	. "$CAP_DIR/selftest_cap2.sh"
	# shellcheck source=tests/golden/capture/selftest_diff.sh
	. "$CAP_DIR/selftest_diff.sh"
	local t all="st_cap_1 st_cap_2 st_cap_3 st_cap_4 st_cap_5_6 st_cap_7 st_cap_8 st_cap_9 st_cap_10 st_cap_11 st_cap_12 st_cap_13 st_cap_14 st_cap_15 st_cap_16 st_diff"
	local -a tests
	read -r -a tests <<<"${NMB_PYREF_SELFTEST_ONLY:-$all}"
	for t in "${tests[@]}"; do
		case " $all " in
		*" $t "*) ;;
		*) nmb_die "unknown self-test $t" ;;
		esac
		printf '== %s\n' "$t"
		"$t"
	done
	if [ -n "${NMB_PYREF_SELFTEST_ONLY:-}" ]; then
		printf 'a part of the self-test (NMB_PYREF_SELFTEST_ONLY): PYREF_SELFTEST.tsv not written\n'
		[ "${#ST_RESULT[@]}" -gt 0 ] && ! printf '%s\n' "${ST_RESULT[@]}" | grep -qx fail
		return
	fi
	st_write
}

# st_write: PYREF_SELFTEST.tsv with every test of goldenfile.SelftestTests.
st_write() {
	local out=$NMB_ROOT/tests/golden/PYREF_SELFTEST.tsv t failed=0 python
	python=$(cat -- "$ST/python-version" 2>/dev/null || echo unknown)
	{
		printf '# The last result of tools/pyref.sh selftest (brief F-05 5.3 point 9); T-CASE-5 checks it in every gate.\n'
		printf 'meta\tnative_commit\t%s\n' "$(git rev-parse HEAD)"
		printf 'meta\treference\t%s\n' "$PYREF_COMMIT"
		printf 'meta\tpython\t%s\n' "$python"
		printf 'meta\tpackages\tpython3 %s, python3.13 %s, libsqlite3-0 %s, tzdata %s\n' "$(root_fact python3)" "$(root_fact python3.13)" "$(root_fact libsqlite3-0)" "$(root_fact tzdata)"
		printf 'meta\tsnapshot\t%s\n' "$NMB_PYREF_SNAPSHOT"
		printf 'meta\tdate\t%s\n' "$(date -u +%Y-%m-%d)"
		printf 'meta\tharness_sha256\t%s\n' "$("$TOOL" harness-hash)"
		for t in T-CAP-{1..16} T-DIFF-1 T-DIFF-2 T-DIFF-5 T-DIFF-6 T-DIFF-7 T-DIFF-8 T-DIFF-9; do
			printf 'test\t%s\t%s\n' "$t" "${ST_RESULT[$t]:-not run}"
		done
	} >"$out"
	for t in "${!ST_RESULT[@]}"; do
		[ "${ST_RESULT[$t]}" = pass ] || failed=$((failed + 1))
	done
	cat -- "$out"
	printf 'selftest: %s failed; details in %s\n' "$failed" "${ST#"$NMB_ROOT"/}/checks.log"
	[ "$failed" -eq 0 ]
}
