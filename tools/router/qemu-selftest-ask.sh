# shellcheck shell=bash
# shellcheck disable=SC2154 # tmp, HERE: qemu-selftest.sh's; expect, mkbin: its functions
# Cases of the guest half's status tries (guest-steps.sh ask, package DIAG-1 O6), sourced by
# qemu-selftest.sh: its own ask() and no_answer(), as written, against a fake nmbd.
set -euo pipefail

ask_cases() {
	# DIAG-1 (O6): the guest half's own ask() (guest-steps.sh, as written) against a fake nmbd that answers
	# no_answer for its first $K calls: asked again on no_answer alone, ASK_TRIES tries at most
	gs_ask="$tmp/gs-ask.sh"
	{
		# shellcheck disable=SC2016 # expanded by the fragment's shell
		printf '%s\n' 'EXE=$1 OUT=$2 ASK_TRIES=3 ASK_GAP_S=0' 'row() { echo "NMB-K $1 $2"; }'
		sed -n '/^no_answer() {$/,/^}$/p; /^ask() {$/,/^}$/p' "$HERE/guest-steps.sh"
		# shellcheck disable=SC2016 # expanded by the fragment's shell
		printf '%s\n' 'shift 2' '{ ask status1 "$@"; echo "rc $rc"; } | tr "\n" " "'
	} >"$gs_ask"
	# shellcheck disable=SC2016 # expanded by the fake
	mkbin "$tmp/nmbd-ask" 'n=$(($(cat "$ASK_N" 2>/dev/null || echo 0) + 1)); echo "$n" >"$ASK_N"
	if [ "$n" -le "$ASK_K" ]; then
		case "$2" in --json) echo "{\"known\":false,\"reason\":\"no_answer\",\"why\":\"timeout\"}" ;; *) printf "daemon: unknown\nreason: no_answer\n" ;; esac
		exit 1
	fi
	case "$ASK_ANSWER" in degraded) printf "daemon: degraded\nerrors: 1 run_write_failed\n"; exit 1 ;; esac
	printf "daemon: ok\n"'
	ask_case() {
		local name=$1 k=$2 answer=$3 pat=$4
		shift 4
		rm -f -- "$tmp/ask.n"
		expect "gs-ask-$name" 0 "$pat" env ASK_N="$tmp/ask.n" ASK_K="$k" ASK_ANSWER="$answer" sh "$gs_ask" "$tmp/nmbd-ask" "$tmp/ask.out" "$@"
	}
	ask_case once 1 ok '^NMB-K status1_try1 no_answer NMB-K status1_tries 2 rc 0 $'
	ask_case json-once 1 ok '^NMB-K status1_try1 no_answer NMB-K status1_tries 2 rc 0 $' --json
	ask_case never 99 ok '^NMB-K status1_try1 no_answer NMB-K status1_try2 no_answer NMB-K status1_tries 3 rc 1 $'
	ask_case answer-at-once 0 ok '^NMB-K status1_tries 1 rc 0 $'
	ask_case degraded-not-asked-again 0 degraded '^NMB-K status1_tries 1 rc 1 $'
}
