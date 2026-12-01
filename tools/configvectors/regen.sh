#!/usr/bin/env bash
# Regenerates the C-01 vectors below spec/vectors/config that derive from keys.json or from
# Python: the store vectors (genstore.py, including load/bad-values-every-key,
# bootcopy/masks-every-secret and the pyread goldens), then the arch digest. Run it after a
# change of spec/config/keys.json (for example a package adding keys); TestArchDigest and
# TestLoadVectors name this script when they fail for that reason.
# Usage: tools/configvectors/regen.sh
# The pyread goldens come from F-05's Debian 13 Python (build/pyref/root-debian13 of the main
# checkout, made by tools/pyref.sh root); NMB_PYREF_ROOT overrides the folder. PC only.
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../lib.sh"
nmb_init

here=$NMB_ROOT/tools/configvectors
root=${NMB_PYREF_ROOT:-$NMB_ROOT/build/pyref/root-debian13}
[ -x "$root/usr/bin/python3.13" ] || nmb_die "no Debian 13 Python at $root (tools/pyref.sh root)"
PYTHONHOME=$root/usr "$root/usr/lib/x86_64-linux-gnu/ld-linux-x86-64.so.2" --library-path "$root/usr/lib/x86_64-linux-gnu" \
	"$root/usr/bin/python3.13" -I "$here/genstore.py" "$NMB_ROOT/spec/vectors/config" \
	"F-05 Debian 13 root build/pyref/root-debian13" "$here/nmb.conf.example.reserved" "$NMB_ROOT/spec/config/keys.json"
cd -- "$NMB_ROOT"
find spec/vectors/config -name '*.json' -print0 | xargs -0 go run ./tools/specfmt
digest=$( { go test -p 1 -count=1 -run '^TestArchDigest$' ./internal/config 2>&1 || true; } | sed -n 's/.*digest \([0-9a-f]\{64\}\), want.*/\1/p')
if [ -n "$digest" ]; then
	sed -i "s/\"sha256\": \"[0-9a-f]*\"/\"sha256\": \"$digest\"/" "$NMB_ROOT/spec/vectors/config/arch/digest.json"
fi
go test -p 1 -count=1 -run 'TestArchDigest|TestLoadVectors|TestStoreVectors' ./internal/config
