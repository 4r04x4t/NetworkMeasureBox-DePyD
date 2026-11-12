#!/bin/sh
# Outer stage of the capture sandbox (brief F-05 5.3 point 3), started by tools/pyref.sh as
#   unshare -rmnp --fork --kill-child sh sandbox.sh USR EXPORT CAP SITE BATCH MNT UID GID OPTS
# It runs as root of a new user namespace (no real privilege), in new mount, network and PID
# namespaces, and builds the capture root on a fresh tmpfs: the Debian 13 root's /usr read only
# with an empty /usr/local, the export at /ref and the driver at /cap read only, the batch's
# inputs at /batch read only, the child hook folder over /usr/lib/python3/dist-packages, an empty
# /etc, /dev/null, and a procfs of the new PID namespace. Then pivot_root, and stage2.sh runs the
# batch as PID 1 of the namespace. Nothing of the host is visible after pivot_root.
# OPTS: comma list; etc_file plants /etc/nmb-planted.txt, etc_site plants
# /etc/python3.13/sitecustomize.py (both only for the self-test, T-CAP-1 and T-CAP-14).
set -eu
[ "$#" -eq 9 ] || {
	echo "sandbox.sh: want 9 arguments" >&2
	exit 2
}
usr=$1 export=$2 cap=$3 site=$4 batch=$5 mnt=$6 uid=$7 gid=$8 opts=$9

ip_cmd=
for p in /usr/sbin/ip /sbin/ip /usr/bin/ip /bin/ip; do
	if [ -x "$p" ]; then
		ip_cmd=$p
		break
	fi
done
[ -n "$ip_cmd" ] || {
	echo "sandbox.sh: no ip command to bring up loopback" >&2
	exit 2
}
"$ip_cmd" link set lo up

R=$mnt
mount -t tmpfs -o size=16m,mode=755 nmbroot "$R"
for d in usr ref cap batch tmp dev proc etc oldroot; do
	mkdir "$R/$d"
done
for d in bin lib lib64 sbin; do
	ln -s "usr/$d" "$R/$d"
done
bind_ro() {
	mount --bind "$1" "$2"
	mount -o remount,bind,ro "$2"
}
bind_ro "$usr" "$R/usr"
if [ -d "$R/usr/local" ]; then
	mount -t tmpfs -o ro,size=4k,mode=755 nmblocal "$R/usr/local"
fi
bind_ro "$export" "$R/ref"
bind_ro "$cap" "$R/cap"
bind_ro "$batch" "$R/batch"
bind_ro "$site" "$R/usr/lib/python3/dist-packages"
touch "$R/dev/null"
mount --bind /dev/null "$R/dev/null"
mount -t proc -o nosuid,nodev,noexec proc "$R/proc"
case ",$opts," in
*,etc_file,*) printf 'planted by the self-test\n' >"$R/etc/nmb-planted.txt" ;;
esac
case ",$opts," in
*,etc_site,*)
	mkdir "$R/etc/python3.13"
	cp "$cap/selftest/planted_sitecustomize.py" "$R/etc/python3.13/sitecustomize.py"
	;;
esac
mount -t tmpfs -o size=1m,mode=1777 nmbtmp "$R/tmp"
mount -o remount,ro,bind "$R"
cd "$R"
pivot_root . oldroot
cd /
exec /bin/sh /cap/stage2.sh "$uid" "$gid"
