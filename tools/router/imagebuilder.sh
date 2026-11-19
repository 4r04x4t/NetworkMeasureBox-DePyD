#!/usr/bin/env bash
# ImageBuilder recipe of the NMB image for the TP-Link TL-WR1043ND v1 on OpenWrt 22.03.7
# (brief RT-1043 3.2, 7: without LuCI, with WireGuard, with the nmbd .ipk). Not run by the gate:
# it needs the OpenWrt 22.03.7 ath79/generic ImageBuilder, which is not in the firmware set.
# Usage: tools/router/imagebuilder.sh IMAGEBUILDER_DIR IPK_DIR
# The image it makes is unsigned; signing and flashing are owner steps (brief 8.3).
set -euo pipefail
[ "$#" -eq 2 ] || { echo "usage: $0 IMAGEBUILDER_DIR IPK_DIR" >&2; exit 2; }
ib=$1 ipkdir=$2
if [ ! -f "$ib/Makefile" ] || [ ! -d "$ib/target/linux/ath79" ]; then
	echo "$ib is not an ath79 ImageBuilder" >&2
	exit 2
fi
readonly PROFILE=tplink_tl-wr1043nd-v1
# Removed: the LuCI web interface and its server (NMB brings its own UI, brief 3.2 / Q-3).
readonly REMOVE=(-luci -luci-ssl -luci-base -luci-mod-admin-full -luci-theme-bootstrap -luci-app-firewall
	-luci-app-opkg -luci-proto-ppp -luci-proto-ipv6 -luci-mod-network -luci-mod-status -luci-mod-system -luci-lib-base
	-luci-lib-ip -luci-lib-jsonc -luci-lib-nixio -liblucihttp-lua -libiwinfo-lua -uhttpd -uhttpd-mod-ubus -rpcd-mod-luci
	-liblucihttp0 -lua -liblua5.1.5)
# Added: WireGuard (N-13 remote access) and the sandbox pieces nmbd's init script uses.
readonly ADD=(kmod-wireguard wireguard-tools procd-ujail procd-seccomp nmbd)
cp -- "$ipkdir"/nmbd_*.ipk "$ib/packages/"
make -C "$ib" image PROFILE="$PROFILE" PACKAGES="${ADD[*]} ${REMOVE[*]}"
ls -l -- "$ib"/bin/targets/ath79/generic/*"$PROFILE"*
