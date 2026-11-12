# shellcheck shell=bash
# Batches of capture runs for tools/pyref.sh (sourced, never run): one sandbox (one capture root)
# per batch, one fresh interpreter per run (brief F-05 5.3 point 4), results as framed base64
# lines from stage2.sh. Needs the variables of pyref_init and pyref_src_checked.

readonly RUN_ID_RE='^[a-z0-9][a-z0-9._-]{0,63}$'
# Time limit of one run, seconds: a capture run, and a differential input (fuzz corpora, brief
# section 9: 10 s per input, the process killed after it).
readonly CAPTURE_SECONDS=120 DIFF_SECONDS=10

# batch_new [SECONDS]: a fresh batch folder (BATCH) with in/runs.tsv, the run time limit, the
# mount point and the output folder.
batch_new() {
	BATCH=$(mktemp -d "$PYREF_DIR/batch.XXXXXX") || nmb_die "mktemp failed"
	mkdir -p -- "$BATCH/in" "$BATCH/mnt" "$BATCH/out"
	: >"$BATCH/in/runs.tsv"
	printf '%s\n' "${1:-$CAPTURE_SECONDS}" >"$BATCH/in/limit"
}

# batch_done: the batch folder is removed after a run that passed (NMB_PYREF_KEEP=1 keeps it).
batch_done() {
	if [ "${NMB_PYREF_KEEP:-}" != 1 ]; then
		rm -rf -- "$BATCH"
	fi
}

# batch_stage RUNDIR INPUTFILE GROUP: one input's folder; GOLDEN is the golden folder in use.
batch_stage() {
	"$TOOL" stage "$2" "$GOLDEN" "$BATCH/in/$1" "$3" >/dev/null
}

# batch_runs DIR INPUTFILE [FLAGS]: the four runs of a staged input, ids DIR.r1 ... DIR.r4.
batch_runs() {
	local dir=$1 flags=${3:-std} n=0 zone seed runs
	runs=$("$TOOL" case-runs "$2") || return 1
	while IFS=$'\t' read -r zone seed; do
		n=$((n + 1))
		batch_add "$dir.r$n" "$dir" "$zone" "$seed" "$flags"
	done <<<"$runs"
}

# batch_add ID DIR ZONE SEED FLAGS: one run line.
batch_add() {
	[[ "$1" =~ $RUN_ID_RE ]] || nmb_die "bad run id $1"
	printf '%s\t%s\t%s\t%s\t%s\n' "$@" >>"$BATCH/in/runs.tsv"
}

# shellcheck disable=SC2120 # the self-test passes OPTS and EXPORT; capture uses the defaults
# batch_run [OPTS [EXPORT]]: run the batch in one sandbox and split the framed output into
# out/<id>.json, out/<id>.err, out/<id>.rc and out/<id>.files/.
batch_run() {
	local opts=${1:-none} export=${2:-$EXPORT_DIR} rc=0
	unshare -rmnp --fork --kill-child sh "$CAP_DIR/sandbox.sh" "$ROOT_DIR/usr" "$export" "$CAP_DIR" \
		"$CAP_DIR/site" "$BATCH/in" "$BATCH/mnt" "$(id -u)" "$(id -g)" "$opts" >"$BATCH/frames" 2>"$BATCH/sandbox.err" || rc=$?
	batch_split
	if [ "$rc" -ne 0 ]; then
		printf 'sandbox exit %s:\n' "$rc"
		cat -- "$BATCH/sandbox.err"
		return 1
	fi
}

batch_split() {
	local tag id name payload
	while IFS=' ' read -r tag id name payload; do
		[[ "$id" =~ $RUN_ID_RE ]] || continue
		case "$tag" in
		RESULT) printf '%s' "$name" | base64 -d >"$BATCH/out/$id.json" ;;
		ERR) printf '%s' "$name" | base64 -d >"$BATCH/out/$id.err" ;;
		END) printf '%s\n' "$name" >"$BATCH/out/$id.rc" ;;
		FILE)
			[[ "$name" =~ ^[A-Za-z0-9._-]+$ ]] || continue
			mkdir -p -- "$BATCH/out/$id.files"
			printf '%s' "$payload" | base64 -d >"$BATCH/out/$id.files/$name"
			;;
		esac
	done <"$BATCH/frames"
}

# run_ok ID: the run ended with exit 0 and wrote its result; otherwise its stderr is printed.
run_ok() {
	if [ "$(cat -- "$BATCH/out/$1.rc" 2>/dev/null)" = 0 ] && [ -s "$BATCH/out/$1.json" ]; then
		return 0
	fi
	printf 'run %s failed (exit %s):\n' "$1" "$(cat -- "$BATCH/out/$1.rc" 2>/dev/null || echo none)"
	cat -- "$BATCH/out/$1.err" 2>/dev/null || true
	return 1
}

# provenance_file HOSTKIND: the provenance fields the capture knows besides the runs. The driver
# is the commit that last changed a harness file (goldentool harness-files), with "+local" when
# one of them has changes not committed: an unrelated commit leaves it as it is, and a local
# change of the driver is never recorded as a commit (verifier F-05a round 3, minor 9).
provenance_file() {
	local driver
	local -a harness
	mapfile -t harness < <("$TOOL" harness-files)
	[ "${#harness[@]}" -gt 0 ] || nmb_die "goldentool harness-files gave no file"
	driver=$(git log -1 --format=%h --abbrev=7 -- "${harness[@]}")
	[ -n "$driver" ] || nmb_die "no commit has changed the harness files yet"
	if [ -n "$(git status --porcelain -- "${harness[@]}")" ]; then
		driver=$driver+local
	fi
	printf '{"ref":"%s","python":"","python_pkg":"python3.13 %s","sqlite":"","root":"%s","snapshot":"%s","host":"%s","driver":"%s","runs":[],"stale":null}\n' \
		"${PYREF_COMMIT:0:7}" "$(root_fact python3.13)" "$ROOT_DESC" "$NMB_PYREF_SNAPSHOT" "$1" "$driver" >"$BATCH/prov-$1.json"
	printf '%s\n' "$BATCH/prov-$1.json"
}

capture_setup() {
	pyref_src_checked
	need_root
	cmd_export >/dev/null
	build_tool
	GOLDEN=${NMB_GOLDEN_DIR:-$NMB_ROOT/tests/golden}
	export NMB_GOLDEN_DIR=$GOLDEN
}

# cmd_capture GROUP [CASE...]: four runs of each case, merged into its python and provenance;
# then the group's source search and the privacy scan. The merge goes into copies in the batch
# folder, and only after the scan passed are they written over the case files: Python output is
# scanned before it is written (brief section 9).
cmd_capture() {
	if [ "$#" -lt 1 ] || ! [[ "$1" =~ ^[a-z][a-z0-9-]{0,31}$ ]]; then
		nmb_die "usage: tools/pyref.sh capture GROUP [CASE...]"
	fi
	local group=$1 i=0 c failed=0
	shift
	capture_setup
	local -a cases=("$@")
	[ "${#cases[@]}" -gt 0 ] || mapfile -t cases < <(find "$GOLDEN/cases/$group" -maxdepth 1 -name '*.json' | sort)
	[ "${#cases[@]}" -gt 0 ] || nmb_die "no case of group $group"
	"$TOOL" validate "${cases[@]}" >/dev/null || nmb_die "a case does not validate"
	batch_new
	for c in "${cases[@]}"; do
		i=$((i + 1))
		"$TOOL" case-input "$c" "$BATCH/c$i.input.json"
		batch_stage "c$i" "$BATCH/c$i.input.json" "$group"
		batch_runs "c$i" "$BATCH/c$i.input.json"
	done
	batch_run none "$EXPORT_DIR" || failed=1
	i=0
	mkdir -p -- "$BATCH/merged"
	for c in "${cases[@]}"; do
		i=$((i + 1))
		cp -- "$c" "$BATCH/merged/c$i.json"
		capture_merge "$BATCH/merged/c$i.json" "c$i" || failed=1
	done
	capture_search "$group" "$i" || failed=1
	if capture_privscan "$BATCH/merged"; then
		capture_write "${cases[@]}"
	else
		failed=1
		printf 'privscan: a hit; nothing was written to the golden folder\n'
	fi
	if [ "$failed" -eq 0 ]; then
		batch_done
	else
		printf 'capture failed; runs kept in %s\n' "${BATCH#"$NMB_ROOT"/}"
	fi
	return "$failed"
}

capture_merge() {
	local case=$1 dir=$2 n hostkind=default
	for n in 1 2 3 4; do
		run_ok "$dir.r$n" || return 1
	done
	if "$TOOL" field "$BATCH/$dir.input.json" host >/dev/null 2>&1; then
		hostkind=case
	fi
	"$TOOL" merge "$case" "$(provenance_file "$hostkind")" "$BATCH/out/$dir".r{1,2,3,4}.json
}

# capture_search GROUP N: the source search over every module the N cases' runs loaded.
capture_search() {
	local group=$1 n=$2 i r
	: >"$BATCH/modules.txt"
	for ((i = 1; i <= n; i++)); do
		for r in 1 2 3 4; do
			[ -s "$BATCH/out/c$i.r$r.json" ] || continue
			"$TOOL" field "$BATCH/out/c$i.r$r.json" modules | tr -d '[]"' | tr ',' '\n' >>"$BATCH/modules.txt"
		done
	done
	mkdir -p -- "$GOLDEN/cases/$group"
	"$TOOL" search "$group" "$EXPORT_DIR" "$BATCH/modules.txt" "$GOLDEN/cases/$group/_search.tsv"
}

# capture_write CASE...: the merged copies over the case files (a copy the merge left as it was,
# a case whose runs failed, changes nothing).
capture_write() {
	local i=0 c
	for c in "$@"; do
		i=$((i + 1))
		cmp -s -- "$BATCH/merged/c$i.json" "$c" || cp -- "$BATCH/merged/c$i.json" "$c"
	done
}

# capture_privscan [DIR]: the privacy scan of the golden folder and of the files in DIR (the
# merged cases not yet written).
capture_privscan() {
	local -a files
	go build -p 1 -trimpath -o "$PYREF_DIR/bin/privscan" ./tools/privscan || return 1
	mapfile -t files < <({
		find "$GOLDEN" -type f -not -path '*/capture/*'
		[ -z "${1:-}" ] || find "$1" -type f
	} | sort)
	if [ -z "${NMB_PRIVATE_VALUES:-}" ]; then
		printf 'privscan: private list: not used (the orchestrator repeats the scan with it before the merge)\n'
	fi
	"$PYREF_DIR/bin/privscan" -allow tools/privscan/allow.txt -repo "$NMB_ROOT" tree "${files[@]}"
}

# cmd_adapter: the Python side of the adapter protocol (ADAPTER_PROTOCOL.md).
cmd_adapter() {
	local group="" in="" out="" kinds=0
	if [ "${1:-}" != --protocol ] || [ "${2:-}" != 1 ]; then
		nmb_die "adapter: only --protocol 1 is spoken"
	fi
	shift 2
	while [ "$#" -gt 0 ]; do
		if [ "$1" = --kinds ]; then
			kinds=1
			shift
			continue
		fi
		[ "$#" -ge 2 ] || nmb_die "adapter: $1 needs a value"
		case "$1" in
		--group) group=$2 ;;
		--in) in=$2 ;;
		--out) out=$2 ;;
		*) nmb_die "adapter: unknown argument $1" ;;
		esac
		shift 2
	done
	[[ "$group" =~ ^[a-z][a-z0-9-]{0,31}$ ]] || nmb_die "adapter: --group is needed"
	capture_setup
	if [ "$kinds" -eq 1 ]; then
		"$TOOL" kinds "$group" python
		return
	fi
	if [ ! -d "$in" ] || [ -z "$out" ]; then
		nmb_die "adapter: --in DIR and --out FILE are needed"
	fi
	adapter_run "$group" "$in" "$out"
}

adapter_run() {
	local group=$1 in=$2 out=$3 i=0 n name
	local -a names
	mapfile -t names < <(cd -- "$in" && LC_ALL=C find . -maxdepth 1 -name '*.json' -type f | sed 's|^\./||' | LC_ALL=C sort)
	batch_new "$DIFF_SECONDS"
	for name in "${names[@]}"; do
		# The names are read line by line: a name with a new line or a space would split.
		[[ "$name" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.json$ ]] || nmb_die "adapter: input file name is not a plain name: $name"
		i=$((i + 1))
		batch_stage "d$i" "$in/$name" "$group" || exit 2
		batch_runs "d$i" "$in/$name"
	done
	batch_run none "$EXPORT_DIR" || exit 2
	: >"$out"
	i=0
	for name in "${names[@]}"; do
		i=$((i + 1))
		for n in 1 2 3 4; do
			run_ok "d$i.r$n" || adapter_stop "$name"
		done
		"$TOOL" python-line "$group" "$in/$name" "$BATCH/out/d$i".r{1,2,3,4}.json >>"$out" || adapter_stop "$name"
	done
	batch_done
}

# adapter_stop NAME: a Python run of one input failed, was not hermetic or ran out of time (10 s
# per input, brief section 9): the differential run stops with exit 2 of the protocol, naming the
# input, and the batch folder with its runs is kept for the finding.
adapter_stop() {
	printf 'adapter: the Python runs of input %s failed or ran out of time (%s s per run); the runs are kept in %s\n' \
		"$1" "$DIFF_SECONDS" "${BATCH#"$NMB_ROOT"/}" >&2
	exit 2
}
