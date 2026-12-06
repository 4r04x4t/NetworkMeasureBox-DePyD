# RTIMG notes: the NMB firmware image without a data stick (2026-12-05)

Board: TP-Link TL-WR1043ND v1, OpenWrt 22.03.7 ath79, 8 MB flash (firmware partition 0x7d0000),
32 MB RAM (about 25 MB usable). nmbd is in the squashfs; no USB stick is needed.

## Data store decision

RAM store with a rare snapshot to the overlay (brief RT-1043 "Flash wear": the RAM ring in /tmp, a
snapshot at most rarely). Writing the data straight to the overlay was rejected: about 400 KB of
minute files a day against 1.6 MB of free overlay, and a write every minute.

- `/etc/init.d/nmb-ramdata` (START 95, before nmbd 99; STOP 15, after nmbd's 10) runs
  `/usr/libexec/nmb-ramdata mount`. When nothing is mounted at `/mnt/nmb-data`, it mounts a tmpfs
  there (1536 KiB, uid/gid 372, 0700, nosuid nodev noexec). A stick that is plugged in is mounted
  over it by the existing worker and is used as before.
- nmbd accepts the stick folder on vfat or tmpfs (`speedstore.Mount.AltFSType`). Everything else
  stays as it was: another device than /mnt, no link followed, uid 372 and 0700.
- Pruning: an instance that runs as user nmb keeps the newest 48 minute files (`pm-*`, about one
  day) every hour.
- Snapshot: everything except `pm-*` (results, outages, open outages, usage) goes into one tar file
  at `/etc/nmb-snap/data.tar` (root, 0700). It is written once a day and at a clean stop, only when
  it changed, and is at most 128 KiB, so the flash gets at most about 2 small writes a day. It is
  restored at boot into the empty tmpfs. The folder is in the sysupgrade keep list
  (`/lib/upgrade/keep.d/nmb-ramdata`).
- What is lost: the minute files on any reboot, and the results since the last snapshot when the
  power is cut.
- Root never opens a file of the store by name. Tar runs as nmb (start-stop-daemon -c) on both
  sides, and root only moves the archive bytes through a pipe.

## WAN access (owner decision 2026-12-05)

TCP 22 and 8080 are open on zone wan only from the IPv4 subnet of the WAN lease, and only when that
subnet is RFC 1918. The hook `/etc/hotplug.d/iface/60-nmb-wan-admin` keeps the rule
`firewall.nmb_wan_admin` (src wan, src_ip the subnet). If the lease is not private, the rule is
switched off. Flash is written only when the rule changes.

nmbd's include no longer opens 8080 from every private source on non-LAN devices. It leaves 8080
on eth0.2 to zone wan and drops it on wlan0 and mob0. This replaces decision B of RT-WEB-1.
SSH stays key-only: the guard keeps both dropbear password options off.

## Security review (changed parts)

- tmpfs store: no exec, no device files, no suid, size-capped. Only nmb can write to it, as on the
  stick.
- Snapshot and restore: a link or name planted by nmb cannot make root read or write another file
  (tar runs as nmb). The archive is size-capped, and it lives in a root-only folder.
- WAN rule: only RFC 1918 subnets with a prefix of 8 to 30 that lie inside their block; never
  0.0.0.0/0 (tools/router/wan-admin-cases.sh). The rule applies only on zone wan, and nmbd's
  8080 still asks for its login. A device on the upstream LAN can now reach ssh (key only) and
  the web login, which is the owner's intent.
- Open: an upstream DHCP server that hands out a different private subnet moves the rule with it.
  This is by design: it is the network in front of the box.
