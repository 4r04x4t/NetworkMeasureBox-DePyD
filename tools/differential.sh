#!/usr/bin/env bash
# Differential runs of Phase 0 (brief docs/briefs/F-05.md 5.5): the same inputs into two or three
# sides that speak the adapter protocol (tests/golden/ADAPTER_PROTOCOL.md), compared by one
# comparison code, every difference classified as known (a case's review names the fault) or a
# finding. PC only, on request; never in the gate.
# Usage:
#   tools/differential.sh [--protocol 1] --group G --sides SIDE,SIDE[,SIDE] INPUTS
#   SIDE:   python | go | c=ADAPTER | mixed:<state_id>=LAUNCHER   (paths inside this repository)
#   INPUTS: --in DIR | --cases | --corpus CALL:KIND:DIR   (DIR of Go fuzz corpus files)
# Report: build/differential/<UTC time>-<pid>/report/{report.tsv,summary.md}.
# Exit status: 0 no finding, 1 findings, 2 an error of the harness or of a side (a missing,
# extra, duplicate or non-canonical line, a side that failed or ran out of time).
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/lib.sh"

readonly SECONDS_PER_INPUT=10

diff_init() {
	if [ "$(id -u)" -eq 0 ]; then
		nmb_die "refuses to run as root (fault KF-0001)"
	fi
	NMB_ROOT=$(git -C "$(dirname -- "${BASH_SOURCE[0]}")" rev-parse --show-toplevel) || nmb_die "not inside a git work tree"
	cd -- "$NMB_ROOT" || nmb_die "cannot enter the repository root"
	nmb_toolchain
	TOOL=$NMB_ROOT/build/pyref/bin/goldentool
	mkdir -p -- "$NMB_ROOT/build/pyref/bin"
	go build -p 1 -trimpath -o "$TOOL" ./tests/golden/goldentool || nmb_die "cannot build goldentool"
	RUN=$NMB_ROOT/build/differential/$(date -u +%Y%m%dT%H%M%SZ)-$$
	mkdir -p -- "$RUN/all" "$RUN/report"
}

parse_args() {
	GROUP="" SIDES="" INPUTS="" INPUT_ARG="" PROTOCOL=1
	while [ "$#" -gt 0 ]; do
		if [ "$1" = --cases ]; then
			INPUTS=cases
			shift
			continue
		fi
		[ "$#" -ge 2 ] || nmb_die "$1 needs a value"
		case "$1" in
		--protocol) PROTOCOL=$2 ;;
		--group) GROUP=$2 ;;
		--sides) SIDES=$2 ;;
		--in) INPUTS=in INPUT_ARG=$2 ;;
		--corpus) INPUTS=corpus INPUT_ARG=$2 ;;
		*) nmb_die "unknown argument $1" ;;
		esac
		shift 2
	done
	[ "$PROTOCOL" = 1 ] || nmb_die "only protocol 1 is spoken (got --protocol $PROTOCOL)"
	[[ "$GROUP" =~ ^[a-z][a-z0-9-]{0,31}$ ]] || nmb_die "--group is needed"
	if [ -z "$SIDES" ] || [ -z "$INPUTS" ]; then
		nmb_die "--sides and one of --in, --cases, --corpus are needed"
	fi
}

collect_inputs() {
	case "$INPUTS" in
	in)
		[ -d "$INPUT_ARG" ] || nmb_die "--in $INPUT_ARG is not a folder"
		find "$INPUT_ARG" -maxdepth 1 -type f -name '*.json' -exec cp -t "$RUN/all" -- {} +
		;;
	cases) "$TOOL" export-cases "$GROUP" "$RUN/all" ;;
	corpus)
		local call kind dir
		IFS=: read -r call kind dir <<<"$INPUT_ARG"
		[ -d "$dir" ] || nmb_die "--corpus needs CALL:KIND:DIR"
		"$TOOL" corpus "$GROUP" "$call" "$kind" "$dir" "$RUN/all"
		;;
	esac
}

# adapter_path PATH: an adapter of another side must lie inside this repository.
adapter_path() {
	local p
	p=$(realpath -e -- "$1") || nmb_die "adapter $1 does not exist"
	case "$p/" in
	"$NMB_ROOT"/*) printf '%s\n' "$p" ;;
	*) nmb_die "adapter $1 lies outside this repository" ;;
	esac
}

go_package() {
	awk -F'\t' -v g="$GROUP" '!/^#/ && $1 == g {print $3}' "${NMB_GOLDEN_DIR:-$NMB_ROOT/tests/golden}/groups.tsv"
}

# go_built: the group's Go package has a TestDifferential.
go_built() {
	local pkg list
	pkg=$(go_package)
	if [ -z "$pkg" ] || [ "$pkg" = - ]; then
		return 1
	fi
	list=$(go test -p 1 -list '^TestDifferential$' "$pkg") || return 2
	grep -qx 'TestDifferential' <<<"$list"
}

# side_kinds NAME ADAPTER: the side's --kinds line into its folder; a mixed state may declare only
# the bridge surfaces that groups.tsv gives it (5.5 table), or the run stops.
side_kinds() {
	local name=$1 adapter=$2 dir=$RUN/side-${1//:/_}
	mkdir -p -- "$dir"
	case "$name" in
	python) tools/pyref.sh adapter --protocol 1 --group "$GROUP" --kinds >"$dir/kinds.json" ;;
	go) nmb_offline go test -p 1 -count=1 -run '^TestDifferential$' "$(go_package)" -args -nmb.diff.kinds="$dir/kinds.json" >"$dir/go.log" ;;
	*) other_side "$dir" 30 "$adapter" --protocol 1 --group "$GROUP" --kinds >"$dir/kinds.json" ;;
	esac
	case "$name" in
	mixed:*) "$TOOL" kinds-within "$GROUP" "$name" "$dir/kinds.json" || nmb_die "side $name declares more than the bridge surfaces" ;;
	esac
}

# other_side DIR SECONDS ADAPTER ARGS...: a c or mixed adapter (brief section 9): offline, an empty
# environment with an empty HOME and its own TMPDIR, under a time limit.
other_side() {
	local dir=$1 limit=$2
	shift 2
	rm -rf -- "${dir:?}/home" "${dir:?}/tmp"
	mkdir -p -- "$dir/home" "$dir/tmp"
	nmb_offline timeout -k 2 "$limit" env -i PATH=/usr/bin:/bin HOME="$dir/home" TMPDIR="$dir/tmp" "$@"
}

# side_run NAME ADAPTER: the side's inputs (those it accepts, read only) and its output file.
side_run() {
	local name=$1 adapter=$2 dir=$RUN/side-${1//:/_} n limit
	"$TOOL" filter "$dir/kinds.json" "$RUN/all" "$dir/in" >/dev/null
	chmod -R a-w -- "$dir/in"
	n=$(find "$dir/in" -name '*.json' | wc -l)
	limit=$((SECONDS_PER_INPUT * n + 30))
	local rc=0
	case "$name" in
	python) timeout "$((limit * 4))" tools/pyref.sh adapter --protocol 1 --group "$GROUP" --in "$dir/in" --out "$dir/out.jsonl" ;;
	go) nmb_offline timeout "$limit" go test -p 1 -count=1 -run '^TestDifferential$' "$(go_package)" -args -nmb.diff.in="$dir/in" -nmb.diff.out="$dir/out.jsonl" >"$dir/go.log" ;;
	*) other_side "$dir" "$limit" "$adapter" --protocol 1 --group "$GROUP" --in "$dir/in" --out "$dir/out.jsonl" ;;
	esac || rc=$?
	chmod u+w -- "$dir/in" # the files stay read only; the folder can be removed again
	return "$rc"
}

main() {
	diff_init
	parse_args "$@"
	collect_inputs
	local spec name adapter rc
	local -a args=() specs
	IFS=, read -r -a specs <<<"$SIDES"
	if [ "${#specs[@]}" -lt 2 ] || [ "${#specs[@]}" -gt 3 ]; then
		nmb_die "--sides names two or three sides"
	fi
	for spec in "${specs[@]}"; do
		name=${spec%%=*} adapter=""
		[ "$spec" = "$name" ] || adapter=$(adapter_path "${spec#*=}")
		case "$name" in
		python | go) ;;
		c | mixed:*) [ -n "$adapter" ] || nmb_die "side $name needs =ADAPTER" ;;
		*) nmb_die "unknown side $name" ;;
		esac
		if [ "$name" = go ]; then
			rc=0
			go_built || rc=$?
			[ "$rc" -ne 2 ] || nmb_die "go test -list failed for group $GROUP"
			if [ "$rc" -ne 0 ]; then
				printf 'not built: group %s (no TestDifferential in its Go package); side go counted as not built\n' "$GROUP"
				continue
			fi
		fi
		side_kinds "$name" "$adapter" || nmb_die "side $name could not answer --kinds"
		side_run "$name" "$adapter" || nmb_die "side $name failed (exit 2 of the protocol)"
		args+=("$name=$RUN/side-${name//:/_}/in:$RUN/side-${name//:/_}/out.jsonl")
	done
	if [ "${#args[@]}" -lt 2 ]; then
		printf 'fewer than two sides built for group %s: nothing compared\n' "$GROUP"
		exit 0
	fi
	printf 'run folder: %s\n' "$RUN"
	"$TOOL" compare "$GROUP" "$RUN/all" "$RUN/report" "${args[@]}"
}

main "$@"
