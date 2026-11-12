#!/bin/sh
# Second stage of the capture sandbox: PID 1 of the PID namespace, inside the capture root (see
# sandbox.sh). It detaches the old root, then runs every line of /batch/runs.tsv
#   <run id> TAB <folder under /batch> TAB <zone> TAB <seed 0|1> TAB <flags>
# flags: std (-s -S -P -B), and for the self-test only isolated (-I), nobytecode (no -B) and
# extraarg (a second argument, which the driver must refuse).
# each as a child (never exec, so PID 1 stays this shell and signals keep their meaning): a new
# tmpfs on /tmp, /tmp/case/ filled from the run's folder with an empty HOME, the run's meminfo
# bound read only over /proc/meminfo, then the driver in a nested user namespace mapped back to
# the real user, with an empty environment but for the listed variables, under a time limit
# (/batch/limit, seconds per run: 120 for a capture, 10 for a differential input; brief section 9),
# after which the driver is killed. Then every process the run left in the PID namespace (a
# wrapper's detached child) is killed before /tmp is replaced, and that run fails: nothing of a
# run may outlive it (5.3 point 3), and such a process could have changed the result after the
# driver wrote it.
# Results go to stdout as framed lines, every payload in base64:
#   BEGIN id / RESULT id <b64> / ERR id <b64> / FILE id name <b64> / END id rc
set -eu
uid=$1 gid=$2
limit=120
if [ -f /batch/limit ]; then
	read -r limit </batch/limit
fi
case "$limit" in
[1-9] | [1-9][0-9] | [1-5][0-9][0-9] | 600) ;;
*)
	echo "stage2.sh: the time limit must be 1-600 seconds" >&2
	exit 2
	;;
esac
readonly limit outlived_rc=70
umount -l /oldroot

# alive_others: true when a process of the PID namespace other than this shell (PID 1) is alive;
# a zombie is not (it holds nothing, and the next wait of this shell reaps it).
alive_others() {
	for d in /proc/[0-9]*; do
		[ "${d#/proc/}" != 1 ] || continue
		st=
		read -r st <"$d/stat" 2>/dev/null || continue
		case "${st##*) }" in
		Z*) ;;
		*) return 0 ;;
		esac
	done
	return 1
}

# reap: kills every other process of the PID namespace; false when there was one.
reap() {
	alive_others || return 0
	kill -9 -1 2>/dev/null || true
	n=0
	while alive_others && [ "$n" -lt 100 ]; do
		sleep 0.05 # an external command: waiting for it also reaps the killed orphans
		n=$((n + 1))
	done
	return 1
}

flags_of() {
	case "$1" in
	std) echo "-s -S -P -B" ;;
	isolated) echo "-I -S -B" ;;
	nobytecode) echo "-s -S -P" ;;
	extraarg) echo "-s -S -P -B" ;;
	*) return 1 ;;
	esac
}

fresh_tmp() {
	umount /proc/meminfo 2>/dev/null || true
	umount -l /tmp
	mount -t tmpfs -o size=256m,mode=1777 nmbtmp /tmp
	mkdir -p /tmp/case/home /tmp/case/export
	cp -R "/batch/$1/." /tmp/case/
	if [ -d /tmp/case/.outside ]; then
		mv /tmp/case/.outside /tmp/outside
	fi
	mv /tmp/case/.meminfo /tmp/.meminfo
	mount --bind /tmp/.meminfo /proc/meminfo
	mount -o remount,bind,ro /proc/meminfo
}

emit() {
	tag=$1 id=$2 file=$3
	printf '%s %s ' "$tag" "$id"
	if [ -f "$file" ]; then
		base64 -w0 "$file"
	fi
	printf '\n'
}

run_one() {
	id=$1 dir=$2 zone=$3 seed=$4 flags=$5
	pyflags=$(flags_of "$flags") || return 2
	extra=
	if [ "$flags" = extraarg ]; then
		extra=second-case
	fi
	fresh_tmp "$dir"
	printf 'BEGIN %s\n' "$id"
	rc=0
	# shellcheck disable=SC2086 # the interpreter flags are separate words on purpose
	timeout -k 2 "$limit" unshare --user --map-user="$uid" --map-group="$gid" -- \
		env -i PATH=/usr/bin LANG=C.UTF-8 COLUMNS=80 HOME=/tmp/case/home TZ="$zone" PYTHONHASHSEED="$seed" \
		python3 $pyflags /cap/driver.py $extra </dev/null >/tmp/run.out 2>/tmp/run.err || rc=$?
	if ! reap; then
		printf 'stage2.sh: a process of run %s outlived it and was killed (nothing of a run may outlive it)\n' "$id" >>/tmp/run.err
		rc=$outlived_rc
	fi
	emit RESULT "$id" /tmp/case/result.json
	emit ERR "$id" /tmp/run.err
	for f in /tmp/case/export/*; do
		if [ -f "$f" ]; then
			printf 'FILE %s %s ' "$id" "${f##*/}"
			base64 -w0 "$f"
			printf '\n'
		fi
	done
	printf 'END %s %s\n' "$id" "$rc"
}

tab=$(printf '\t')
while IFS="$tab" read -r id dir zone seed flags; do
	[ -n "$id" ] || continue
	run_one "$id" "$dir" "$zone" "$seed" "$flags"
done </batch/runs.tsv
