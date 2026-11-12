#!/usr/bin/env bash
# The Python reference of Phase 0 (brief docs/briefs/F-05.md 5.3): exports the Python version at
# a fixed commit, builds a Debian 13 root with its Python 3.13 without root, and runs captures in
# a sandbox of its own (user, mount, network and PID namespaces, pivot_root, audit hook).
# PC only, never in the gate; never as root.
# Usage:
#   tools/pyref.sh root                    build the Debian 13 root once (one download, pinned)
#   tools/pyref.sh export                  export NMB_PYREF of NMB_SRC into build/pyref/
#   tools/pyref.sh capture GROUP [CASE...] capture the group's cases (python and provenance only)
#   tools/pyref.sh adapter --protocol 1 --group G (--kinds | --in DIR --out FILE)
#   tools/pyref.sh selftest                the harness tests T-CAP-1..16, T-DIFF-1..9
# Knobs: NMB_SRC (the Python repository, as tools/register.sh), NMB_PYREF (commit, default ad3758c),
# NMB_PYREF_SNAPSHOT (snapshot.debian.org time stamp, default 20261110T000000Z), NMB_PYREF_ISO
# (the I-06 amd64 netinst ISO the archive keyring comes from).
# Exit status: 0 done, 1 a capture or self-test failed, 2 usage or environment error.
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/lib.sh"

readonly PYREF_DEFAULT=ad3758c
readonly SNAPSHOT_DEFAULT=20261110T000000Z
# The I-06 ISO (docs/images/debian-13.7.0.md section 1, checked there against the signed SHA256SUMS)
# and the archive keyring inside it (checked against the ISO's md5sum.txt, and pinned here).
readonly ISO_SHA256=a7ef94ac2fb9a7fec454552abd629b7cc9d5155c886165a45649f5ce6167e355
readonly KEYRING_DEB=pool/main/d/debian-archive-keyring/debian-archive-keyring_2025.1_all.deb
readonly KEYRING_SHA256=9ea7778e443144ca490668737a8ab22dd3e748bb99e805e22ec055abeb3c7fac
readonly KEYRING_PGP=./usr/share/keyrings/debian-archive-keyring.pgp
readonly KEYRING_PGP_SHA256=506b815cbb32d9b6066b4a2aa524071e071761e7e7f68c3ac74f3061ba852017
readonly ROOT_PACKAGES=python3,tzdata,mount
readonly ROOT_DESC="debian 13, mmdebstrap essential + python3 tzdata mount"

pyref_init() {
	if [ "$(id -u)" -eq 0 ]; then
		nmb_die "refuses to run as root (fault KF-0001)"
	fi
	NMB_ROOT=$(git -C "$(dirname -- "${BASH_SOURCE[0]}")" rev-parse --show-toplevel) || nmb_die "not inside a git work tree"
	cd -- "$NMB_ROOT" || nmb_die "cannot enter the repository root"
	PYREF_DIR=$NMB_ROOT/build/pyref
	ROOT_DIR=$PYREF_DIR/root-debian13
	CAP_DIR=$NMB_ROOT/tests/golden/capture
	TOOL=$PYREF_DIR/bin/goldentool
	NMB_PYREF_SNAPSHOT=${NMB_PYREF_SNAPSHOT:-$SNAPSHOT_DEFAULT}
	[[ "$NMB_PYREF_SNAPSHOT" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || nmb_die "NMB_PYREF_SNAPSHOT must look like 20261110T000000Z"
	mkdir -p -- "$PYREF_DIR/bin"
}

# pyref_src_checked: NMB_SRC as tools/register.sh checks it (absolute, plain characters, outside
# this repository; to move into one function of tools/lib.sh, brief section 12), and a git work
# tree without local changes; NMB_PYREF a commit of it.
pyref_src_checked() {
	NMB_SRC=${NMB_SRC:-$HOME/src/NetworkMeasureBox}
	[[ "$NMB_SRC" =~ ^/[A-Za-z0-9._/+-]+$ ]] || nmb_die "NMB_SRC must be an absolute path of plain characters"
	case "$NMB_SRC/" in
	"$NMB_ROOT"/*) nmb_die "NMB_SRC must lie outside this repository" ;;
	esac
	[ "$(git -C "$NMB_SRC" rev-parse --is-inside-work-tree 2>/dev/null)" = true ] || nmb_die "NMB_SRC is not a git work tree"
	[ -z "$(git -C "$NMB_SRC" status --porcelain)" ] || nmb_die "NMB_SRC has local changes; the reference is read from a clean tree"
	NMB_PYREF=${NMB_PYREF:-$PYREF_DEFAULT}
	[[ "$NMB_PYREF" =~ ^[0-9a-f]{7,40}$ ]] || nmb_die "NMB_PYREF must be a hex commit id"
	PYREF_COMMIT=$(git -C "$NMB_SRC" rev-parse --verify --quiet "$NMB_PYREF^{commit}") || nmb_die "NMB_PYREF $NMB_PYREF is not a commit of NMB_SRC"
	EXPORT_DIR=$PYREF_DIR/export-$PYREF_COMMIT
	export NMB_SRC
}

build_tool() {
	nmb_toolchain
	go build -p 1 -trimpath -o "$TOOL" ./tests/golden/goldentool || nmb_die "cannot build goldentool"
}

cmd_export() {
	pyref_src_checked
	if [ -f "$EXPORT_DIR/.complete" ]; then
		printf 'export %s exists\n' "$PYREF_COMMIT"
		return 0
	fi
	rm -rf -- "$EXPORT_DIR"
	mkdir -p -- "$EXPORT_DIR"
	git -C "$NMB_SRC" archive --format=tar "$PYREF_COMMIT" | tar -x -C "$EXPORT_DIR" -f -
	if find "$EXPORT_DIR" -name __pycache__ -print -quit | grep -q .; then
		nmb_die "the export holds __pycache__"
	fi
	printf '%s\n' "$PYREF_COMMIT" >"$EXPORT_DIR/.complete"
	printf 'exported %s into %s\n' "$PYREF_COMMIT" "${EXPORT_DIR#"$NMB_ROOT"/}"
}

# cmd_root builds the root once; a second call only prints what is there (no second download).
cmd_root() {
	if [ -f "$ROOT_DIR.versions.tsv" ] && [ -x "$ROOT_DIR/usr/bin/python3" ]; then
		printf 'root exists (remove %s to rebuild):\n' "${ROOT_DIR#"$NMB_ROOT"/}"
		cat -- "$ROOT_DIR.versions.tsv"
		return 0
	fi
	local iso=${NMB_PYREF_ISO:-$HOME/src/NMB-depythonization-firmwares/platforms/x86-64/debian-13.7.0-amd64-netinst.iso}
	if ! [[ "$iso" =~ ^/[A-Za-z0-9._/+-]+$ ]] || [ ! -f "$iso" ]; then
		nmb_die "NMB_PYREF_ISO must name the I-06 amd64 netinst ISO"
	fi
	local t
	for t in mmdebstrap bsdtar; do
		command -v "$t" >/dev/null || nmb_die "$t is needed to build the root"
	done
	printf 'checking the ISO (%s)\n' "${iso##*/}"
	[ "$(sha256sum -- "$iso" | cut -d' ' -f1)" = "$ISO_SHA256" ] || nmb_die "the ISO's SHA-256 is not the one I-06 verified"
	local stage
	stage=$(mktemp -d /tmp/nmb-F-05.XXXXXX) || nmb_die "mktemp failed"
	# shellcheck disable=SC2064 # the folder is fixed now
	trap "rm -rf -- '$stage'" EXIT
	chmod 755 "$stage"
	root_keyring "$iso" "$stage"
	root_build "$stage"
	rm -rf -- "$stage"
	trap - EXIT
}

root_keyring() {
	local iso=$1 stage=$2 md5
	mkdir -p -- "$stage/iso" "$stage/deb"
	bsdtar -x -f "$iso" -C "$stage/iso" md5sum.txt "$KEYRING_DEB" || nmb_die "bsdtar could not read the ISO"
	md5=$(md5sum -- "$stage/iso/$KEYRING_DEB" | cut -d' ' -f1)
	grep -qx "$md5  ./$KEYRING_DEB" "$stage/iso/md5sum.txt" || nmb_die "the keyring package does not match the ISO's md5sum.txt"
	[ "$(sha256sum -- "$stage/iso/$KEYRING_DEB" | cut -d' ' -f1)" = "$KEYRING_SHA256" ] || nmb_die "the keyring package's SHA-256 is not the pinned one"
	bsdtar -x -f "$stage/iso/$KEYRING_DEB" -C "$stage/deb" data.tar.xz || nmb_die "bsdtar could not read the keyring package"
	bsdtar -x -f "$stage/deb/data.tar.xz" -C "$stage/deb" "$KEYRING_PGP" || nmb_die "the keyring package holds no archive keyring"
	[ "$(sha256sum -- "$stage/deb/$KEYRING_PGP" | cut -d' ' -f1)" = "$KEYRING_PGP_SHA256" ] || nmb_die "the archive keyring's SHA-256 is not the pinned one"
	cp -- "$stage/deb/$KEYRING_PGP" "$stage/keyring.pgp"
	chmod 644 "$stage/keyring.pgp"
}

root_build() {
	local stage=$1 tar=$PYREF_DIR/root-debian13.tar mirror
	mirror=http://snapshot.debian.org/archive/debian/$NMB_PYREF_SNAPSHOT/
	printf 'mmdebstrap from %s (one download)\n' "$mirror"
	mmdebstrap --mode=unshare --variant=essential --include="$ROOT_PACKAGES" --keyring="$stage/keyring.pgp" \
		--aptopt='Acquire::Check-Valid-Until "false"' --format=tar trixie - "$mirror" >"$tar.part" || nmb_die "mmdebstrap failed"
	mv -- "$tar.part" "$tar"
	rm -rf -- "$ROOT_DIR"
	mkdir -p -- "$ROOT_DIR"
	tar -x --no-same-owner -C "$ROOT_DIR" -f "$tar" ./usr ./var/lib/dpkg/status ./etc/apt/sources.list || nmb_die "unpacking the root failed"
	root_versions >"$ROOT_DIR.versions.tsv.part"
	mv -- "$ROOT_DIR.versions.tsv.part" "$ROOT_DIR.versions.tsv"
	cat -- "$ROOT_DIR.versions.tsv"
}

# root_versions: the facts that go into provenance and PYREF_SELFTEST.tsv.
root_versions() {
	local status=$ROOT_DIR/var/lib/dpkg/status p
	printf 'snapshot\t%s\n' "$NMB_PYREF_SNAPSHOT"
	printf 'tar_sha256\t%s\n' "$(sha256sum -- "$PYREF_DIR/root-debian13.tar" | cut -d' ' -f1)"
	printf 'packages\t%s\n' "$(grep -c '^Package: ' "$status")"
	for p in python3 python3.13 libsqlite3-0 tzdata; do
		printf '%s\t%s\n' "$p" "$(awk -v p="$p" '$1 == "Package:" {on = ($2 == p)} on && $1 == "Version:" {print $2; exit}' "$status")"
	done
	printf 'sources\t%s\n' "$(grep -o 'snapshot.debian.org/archive/debian/[0-9TZ]*' "$ROOT_DIR/etc/apt/sources.list" | head -n1)"
}

root_fact() {
	awk -F'\t' -v k="$1" '$1 == k {print $2}' "$ROOT_DIR.versions.tsv"
}

need_root() {
	if [ ! -x "$ROOT_DIR/usr/bin/python3" ] || [ ! -f "$ROOT_DIR.versions.tsv" ]; then
		nmb_die "no capture root: run tools/pyref.sh root"
	fi
}

# shellcheck source=tests/golden/capture/batch.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../tests/golden/capture/batch.sh"

main() {
	pyref_init
	[ "$#" -gt 0 ] || nmb_die "usage: tools/pyref.sh root|export|capture|adapter|selftest ..."
	local cmd=$1
	shift
	case "$cmd" in
	root) cmd_root "$@" ;;
	export) cmd_export "$@" ;;
	capture) cmd_capture "$@" ;;
	adapter) cmd_adapter "$@" ;;
	selftest)
		# shellcheck source=tests/golden/capture/selftest.sh
		. "$CAP_DIR/selftest.sh"
		cmd_selftest "$@"
		;;
	*) nmb_die "unknown command $cmd" ;;
	esac
}

main "$@"
