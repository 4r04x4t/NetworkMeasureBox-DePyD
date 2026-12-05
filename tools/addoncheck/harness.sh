#!/usr/bin/env bash
# Harness of the add-on checker under its real unit sandbox (package P-09s). Run as a user with
# sudo on a systemd host, from the repository root, with a built nmbd and probe:
#   tools/addoncheck/harness.sh NMBD PROBE
# It installs the packaged socket and service, renamed nmb-addon-check-harness*, into the
# runtime unit folder /run/systemd/system (gone at reboot; nothing under /etc or /usr), with only
# these changes: ExecStart names the copy of nmbd (or of the probe) in /run, the socket lies in
# /run and belongs to the calling user. Every [Service] key is the packaged one. It then sends
# files over the socket, checks the verdicts, runs the probe the same way (it must be refused
# every forbidden call), and removes everything again.
set -euo pipefail
NMBD=$1; PROBE=$2
SRC=packaging/systemd
D=/run/nmb-addoncheck-harness
U=/run/systemd/system
me=$(id -un)
# shellcheck disable=SC2317 # run by the EXIT trap
cleanup() {
  for n in harness harness-probe; do sudo systemctl stop "nmb-addon-check-$n.socket" 2>/dev/null || true; done
  sudo rm -f "$U"/nmb-addon-check-harness*; sudo systemctl daemon-reload; sudo rm -rf "$D"
}
trap cleanup EXIT
sudo rm -rf $D; sudo install -d -m 0755 $D
sudo install -m 0755 "$NMBD" $D/nmbd; sudo install -m 0755 "$PROBE" $D/probe
for n in harness harness-probe; do
  exe="$D/nmbd --addon-check"; [ $n = harness-probe ] && exe="$D/probe"
  sed -e "s|^ExecStart=.*|ExecStart=$exe|" "$SRC/nmb-addon-check@.service" | sudo tee "$U/nmb-addon-check-$n@.service" >/dev/null
  sed -e "s|^ListenStream=.*|ListenStream=$D/$n.sock|" -e "s|^SocketUser=.*|SocketUser=$me|" -e "s|^SocketGroup=.*|SocketGroup=$(id -gn)|" \
    "$SRC/nmb-addon-check.socket" | sudo tee "$U/nmb-addon-check-$n.socket" >/dev/null
done
sudo systemctl daemon-reload
sudo systemctl start nmb-addon-check-harness.socket nmb-addon-check-harness-probe.socket
ask() { python3 -I -c 'import socket,sys
s=socket.socket(socket.AF_UNIX); s.settimeout(10); s.connect(sys.argv[1]); s.sendall(sys.stdin.buffer.read())
out=b""
while True:
    b=s.recv(4096)
    if not b: break
    out+=b
sys.stdout.write(out.decode("ascii","replace"))' "$1"; }
fail=0
navy=addons/theme/navy.json
n=$(stat -c %s $navy)
out=$( { printf 'nmb-addon-check/1 theme %s\n' "$n"; cat $navy; } | ask $D/harness.sock || true)
case "$out" in *accepted*navy*) echo "PASS accepted official file";; *) echo "FAIL accepted: $out"; fail=1;; esac
out=$(printf 'nmb-addon-check/1 theme 2\n{}' | ask $D/harness.sock || true)
case "$out" in *refused*) echo "PASS refused bad file";; *) echo "FAIL refused: $out"; fail=1;; esac
for f in addons/theme/*.json; do
  m=$(stat -c %s "$f")
  out=$( { printf 'nmb-addon-check/1 theme %s\n' "$m"; cat "$f"; } | ask $D/harness.sock || true)
  case "$out" in *accepted*) ;; *) echo "FAIL $f: $out"; fail=1;; esac
done
start=$(date +%s%N)
{ printf 'nmb-addon-check/1 theme %s\n' "$n"; cat $navy; } | ask $D/harness.sock >/dev/null || true
echo "one check over the socket: $(( ($(date +%s%N) - start) / 1000000 )) ms"
out=$(ask $D/harness-probe.sock </dev/null 2>&1 || true)
while IFS= read -r l; do printf '  probe: %s\n' "$l"; done <<<"$out"
if echo "$out" | grep -q ALLOWED || ! echo "$out" | grep -q '^uid'; then echo "FAIL forbidden calls"; fail=1; else echo "PASS forbidden calls refused"; fi
exit $fail
