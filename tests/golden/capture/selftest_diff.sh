# shellcheck shell=bash
# The differential tests T-DIFF-1, -2, -5..9 of tools/pyref.sh selftest (sourced by selftest.sh),
# through tools/differential.sh with the Python side, the Go adapter of group selftest and stub
# adapters written as POSIX shell scripts (side c and side mixed:selftest-1).

readonly ST_LINE_A='{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"json","output":{"value":"x"}},"side":"SIDE"}'
readonly ST_LINE_B='{"error_kind":null,"events":null,"id":"b.json","log":null,"output":{"encoding":"json","output":12},"side":"SIDE"}'

# st_stub NAME SIDE MODE KINDS LINE...: a stub adapter in build/ (inside the repository, as the
# tool requires) that answers --kinds with KINDS and every input with the canned line of its
# position; MODE wrong changes the first answer, missing drops the last, duplicate repeats the
# first, noncanonical adds a space to the first.
st_stub() {
	local side=$2 mode=$3 kinds=$4 dir=$ST/stubs/$1 i=0 line
	shift 4
	mkdir -p -- "$dir"
	for line in "$@"; do
		i=$((i + 1))
		printf '%s\n' "${line//SIDE/$side}" >"$dir/answer$i"
	done
	case "$mode" in
	wrong) sed -i 's/"value":"x"/"value":"y"/' "$dir/answer1" ;;
	missing) rm -f -- "$dir/answer$i" ;;
	duplicate) cp -- "$dir/answer1" "$dir/answer2" ;;
	noncanonical) sed -i 's/"side":/"side": /' "$dir/answer1" ;;
	esac
	printf '%s\n' "$kinds" >"$dir/kinds"
	cat >"$dir/adapter" <<STUB
#!/bin/sh
# Stub adapter of the self-test: answers the adapter protocol from canned lines.
set -eu
[ "\$1" = --protocol ] && [ "\$2" = 1 ] || exit 2
[ "\$3" = --group ] || exit 2
if [ "\$5" = --kinds ]; then
	cat "$dir/kinds"
	exit 0
fi
[ "\$5" = --in ] && [ "\$7" = --out ] || exit 2
out=\$8
: >"\$out"
i=0
for f in \$(cd "\$6" && LC_ALL=C ls); do
	i=\$((i + 1))
	if [ -f "$dir/answer\$i" ]; then
		cat "$dir/answer\$i" >>"\$out"
	fi
done
STUB
	chmod 755 "$dir/adapter"
	printf '%s\n' "$dir/adapter"
}

st_diff_inputs() {
	rm -rf -- "$ST/din"
	mkdir -p -- "$ST/din"
	printf '%s\n' '{"kind":"call","call":"echo","args":{"value":"x"}}' >"$ST/din/a.json"
	printf '%s\n' '{"kind":"text","call":"parse_int","text":"12"}' >"$ST/din/b.json"
}

# st_diff_run TEST WANT-RC LOG ARGS...: tools/differential.sh must exit WANT-RC.
st_diff_run() {
	local test=$1 want=$2 log=$ST/$3.log rc=0
	shift 3
	"$NMB_ROOT/tools/differential.sh" --group selftest "$@" >"$log" 2>&1 || rc=$?
	st_check "$test" "differential exit $rc, want $want ($log)" test "$rc" -eq "$want"
}

st_diff() {
	st_golden "$ST/dgolden"
	st_diff_inputs
	local kinds_c='{"calls":["echo","panic_now","parse_int"],"kinds":["call","exchange","text"]}'
	local kinds_m='{"calls":["echo","nmb-cli"],"kinds":["call","command","exchange"]}'
	local ok wrong missing dup noncanon mixed lying
	ok=$(st_stub ok c ok "$kinds_c" "$ST_LINE_A" "$ST_LINE_B")
	wrong=$(st_stub wrong c wrong "$kinds_c" "$ST_LINE_A" "$ST_LINE_B")
	missing=$(st_stub missing c missing "$kinds_c" "$ST_LINE_A" "$ST_LINE_B")
	dup=$(st_stub dup c duplicate "$kinds_c" "$ST_LINE_A" "$ST_LINE_B")
	noncanon=$(st_stub noncanon c noncanonical "$kinds_c" "$ST_LINE_A" "$ST_LINE_B")
	mixed=$(st_stub mixed mixed:selftest-1 ok "$kinds_m" "$ST_LINE_A")
	# Declares only bridge surfaces (so it passes kinds-within) and then gives no line for the
	# bridge call it was sent (verifier, round 2: the old stub stopped at kinds-within first).
	lying=$(st_stub lying mixed:selftest-1 missing "$kinds_m" "$ST_LINE_A")
	st_diff_run T-DIFF-8 0 d8-ok --sides "python,go,c=$ok" --in "$ST/din"
	st_diff_run T-DIFF-8 1 d8-wrong --sides "python,go,c=$wrong" --in "$ST/din"
	st_check T-DIFF-8 "the wrong line is not two findings (against python and go)" st_grep "$ST/d8-wrong.log" "2 findings"
	st_diff_report_names T-DIFF-8 d8-wrong c
	st_diff_run T-DIFF-8 2 d8-missing --sides "python,go,c=$missing" --in "$ST/din"
	st_diff_run T-DIFF-8 2 d8-dup --sides "python,go,c=$dup" --in "$ST/din"
	st_diff_run T-DIFF-8 2 d8-noncanon --sides "python,go,c=$noncanon" --in "$ST/din"
	st_diff_run T-DIFF-8 2 d8-protocol --protocol 2 --sides "python,go" --in "$ST/din"
	st_diff_run T-DIFF-8 0 d8-mixed --sides "python,go,mixed:selftest-1=$mixed" --in "$ST/din"
	st_check T-DIFF-8 "function call to the mixed side not reported as not applicable" st_grep "$ST/d8-mixed.log" "1 not applicable"
	st_diff_run T-DIFF-8 2 d8-lying --sides "python,go,mixed:selftest-1=$lying" --in "$ST/din"
	st_check T-DIFF-8 "a declared kind without its line not named" st_grep "$ST/d8-lying.log" "side mixed:selftest-1 gave 0 lines for 1 inputs"
	# A mixed state that declares a text parser (not a bridge surface) and answers it: refused
	# before any input reaches it (verifier, round 1).
	local nonbridge
	nonbridge=$(st_stub nonbridge mixed:selftest-1 ok '{"calls":["echo","parse_int"],"kinds":["call","text"]}' "$ST_LINE_A" "$ST_LINE_B")
	st_diff_run T-DIFF-8 2 d8-nonbridge --sides "python,go,mixed:selftest-1=$nonbridge" --in "$ST/din"
	st_check T-DIFF-8 "a non-bridge declaration not named" st_grep "$ST/d8-nonbridge.log" "more than the bridge surfaces"
	# T-DIFF-1: a planted wrong native output is a finding, exit 1 (the c stub above).
	st_diff_run T-DIFF-1 1 d1 --sides "go,c=$wrong" --in "$ST/din"
	st_diff_2
	st_diff_5
	st_diff_6 "$kinds_m"
	st_diff_7 "$ok"
	st_diff_9
}

# st_diff_report_names TEST LOG SIDE: the run's report has a finding with a value of SIDE.
st_diff_report_names() {
	local dir
	dir=$(sed -n 's/^run folder: //p' "$ST/$2.log")
	st_check "$1" "report does not name side $3" st_report_has "$dir/report/report.tsv" '*' '*' finding "$3"
}

# st_report_has REPORT INPUT FIELD CLASS SIDE...: report.tsv (one column per side, brief 5.5) has
# a row of INPUT and FIELD ("*" for any) in CLASS with a value in the column of each SIDE.
st_report_has() {
	local report=$1 input=$2 field=$3 class=$4
	shift 4
	awk -F'\t' -v input="$input" -v field="$field" -v class="$class" -v sides="$*" '
		NR == 1 { for (i = 1; i <= NF; i++) col[$i] = i; next }
		(input == "*" || $1 == input) && (field == "*" || $3 == field) && $col["class"] == class {
			n = split(sides, s, " ")
			ok = 1
			for (i = 1; i <= n; i++) if (!(s[i] in col) || $col[s[i]] == "-" || $col[s[i]] == "n/a") ok = 0
			if (ok) found = 1
		}
		END { exit found ? 0 : 1 }' "$report"
}

# T-DIFF-2: a difference that a python_wrong case covers is known, exit 0.
st_diff_2() {
	st_case arabic-digits '{"kind":"text","call":"parse_int","text":"١٢"}'
	st_capture none "$EXPORT_DIR" std arabic-digits
	"$TOOL" plant-review "$(st_casefile arabic-digits)" python_wrong F05-P5 refused >>"$ST/checks.log" 2>&1
	st_diff_run T-DIFF-2 0 d2 --sides python,go --cases
	st_check T-DIFF-2 "not classified as known" st_grep "$ST/d2.log" "0 findings, 2 known"
	# --cases takes no value: the arguments after it still count.
	local rc=0
	"$NMB_ROOT/tools/differential.sh" --cases --group selftest --sides python,go >"$ST/d2-first.log" 2>&1 || rc=$?
	st_check T-DIFF-2 "--cases first: exit $rc" test "$rc" -eq 0
	st_check T-DIFF-2 "--cases first: not classified as known" st_grep "$ST/d2-first.log" "0 findings, 2 known"
}

# T-DIFF-5: fuzz corpus files go to both sides; a Python exception against a native result (c4:
# 4,301 digits, above the int() digit limit of Python 3.11 and later, where the native side reads
# 5), and a Python result against a native refusal (c3), are each reported with both sides.
st_diff_5() {
	local dir=$ST/corpus/FuzzParseInt zeros
	mkdir -p -- "$dir"
	zeros=$(printf '%04300d' 0)
	printf 'go test fuzz v1\nstring("42")\n' >"$dir/c1"
	printf 'go test fuzz v1\nstring("x")\n' >"$dir/c2"
	printf 'go test fuzz v1\nstring("\\u0661\\u0662")\n' >"$dir/c3"
	printf 'go test fuzz v1\nstring("%s5")\n' "$zeros" >"$dir/c4"
	st_diff_run T-DIFF-5 1 d5 --sides python,go --corpus "parse_int:text:$dir"
	local run
	run=$(sed -n 's/^run folder: //p' "$ST/d5.log")
	st_check T-DIFF-5 "the finding is not on the Arabic-Indic input" st_report_has "$run/report/report.tsv" corpus-c3.json error_kind finding python go
	st_check T-DIFF-5 "a Python exception against a native result not reported" st_report_has "$run/report/report.tsv" corpus-c4.json error_kind finding python go
	st_check T-DIFF-5 "the native result of c4 not reported" st_report_has "$run/report/report.tsv" corpus-c4.json encoding finding python go
	st_check T-DIFF-5 "an equal input was a finding" st_not_grep "$run/report/report.tsv" "corpus-c1.json"
}

st_not_grep() {
	! grep -q -- "$2" "$1"
}

# T-DIFF-6 through the tool: the Go echo adapter and the mixed stub against a recorded exchange
# give no finding; the recording with a changed byte in frame 2 gives a finding naming frame 2.
st_diff_6() {
	local kinds_m=$1 mixed
	rm -rf -- "$ST/dex" && mkdir -p -- "$ST/dex"
	printf '%s\n' '{"kind":"exchange","role":"server","frames":[{"dir":"to_box","data":"6869","note":""},{"dir":"from_box","data":"6869","note":""}]}' >"$ST/dex/a.json"
	mixed=$(st_stub mixed6 mixed:selftest-1 ok "$kinds_m" '{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"none","frames":[{"data":"6869","dir":"to_box","note":""},{"data":"6869","dir":"from_box","note":""}],"output":null},"side":"SIDE"}')
	st_diff_run T-DIFF-6 0 d6 --sides "go,mixed:selftest-1=$mixed" --in "$ST/dex"
	sed -i 's/"from_box","data":"6869"/"from_box","data":"686a"/' "$ST/dex/a.json"
	st_diff_run T-DIFF-6 1 d6-changed --sides "go,mixed:selftest-1=$mixed" --in "$ST/dex"
	local run
	run=$(sed -n 's/^run folder: //p' "$ST/d6-changed.log")
	st_check T-DIFF-6 "the finding does not name frame 2" st_report_has "$run/report/report.tsv" a.json "frame 2 data" finding recording go
}

# T-DIFF-7: a group whose Go package has no TestDifferential is "not built", exit 0; an adapter
# that panics stops the tool with exit 2.
st_diff_7() {
	local ok=$1
	printf 'ghost\tF-05\tnmb/tests/golden/goldenfile\tcall\techo\t-\t-\t-\t-\t-\t-\n' >>"$GOLDEN/groups.tsv"
	local rc=0
	"$NMB_ROOT/tools/differential.sh" --group ghost --sides python,go --in "$ST/din" >"$ST/d7.log" 2>&1 || rc=$?
	st_check T-DIFF-7 "unbuilt group: exit $rc" test "$rc" -eq 0
	st_check T-DIFF-7 "not reported as not built" st_grep "$ST/d7.log" "not built: group ghost"
	rm -rf -- "$ST/dpanic" && mkdir -p -- "$ST/dpanic"
	printf '%s\n' '{"kind":"call","call":"panic_now"}' >"$ST/dpanic/a.json"
	st_diff_run T-DIFF-7 2 d7-panic --sides "go,c=$ok" --in "$ST/dpanic"
}

# T-DIFF-9: one process per input: the same inputs in two name orders give the same Python lines,
# and a module global set by one input is the default for the next in both orders.
st_diff_9() {
	local d1=$NMB_ROOT/build/differential/selftest-order1 d2=$NMB_ROOT/build/differential/selftest-order2
	rm -rf -- "$d1" "$d2"
	mkdir -p -- "$d1/in" "$d2/in"
	printf '%s\n' '{"kind":"call","call":"global_set"}' >"$d1/in/a.json"
	printf '%s\n' '{"kind":"call","call":"global_get"}' >"$d1/in/b.json"
	cp -- "$d1/in/a.json" "$d2/in/b.json"
	cp -- "$d1/in/b.json" "$d2/in/a.json"
	"$NMB_ROOT/tools/pyref.sh" adapter --protocol 1 --group selftest --in "$d1/in" --out "$d1/py.jsonl" >>"$ST/checks.log" 2>&1
	"$NMB_ROOT/tools/pyref.sh" adapter --protocol 1 --group selftest --in "$d2/in" --out "$d2/py.jsonl" >>"$ST/checks.log" 2>&1
	st_check T-DIFF-9 "global seen by the next input (order 1)" grep -q '"id":"b.json".*"output":"default"' "$d1/py.jsonl"
	st_check T-DIFF-9 "global seen by the next input (order 2)" grep -q '"id":"a.json".*"output":"default"' "$d2/py.jsonl"
	st_check T-DIFF-9 "lines depend on the order" test "$(sed 's/"id":"[ab].json",//' "$d1/py.jsonl" | sort)" = "$(sed 's/"id":"[ab].json",//' "$d2/py.jsonl" | sort)"
}
