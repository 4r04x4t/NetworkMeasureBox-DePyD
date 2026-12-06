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

## RTGAPS (2026-12-06): GeoIP, regdomain, debug summary, snapshot rotation

### GeoIP and Wi-Fi regdomain: decision

The router build of nmbd links no net/http and no TLS (router-deps.txt), and that stays so. The
lookup uses what the image already has: `uclient-fetch` with `libustream-wolfssl` and `ca-bundle`
(all in image-packages.lock), with the certificate checked. The country is not taken from the
generic host because the router must work alone.

- `/usr/libexec/nmb-geo` runs under `/etc/init.d/nmb-geo` (procd, START 96, root). The fetch of
  `https://ipinfo.io/country` runs as user nmb (start-stop-daemon -c). Root reads at most 8 bytes
  of the answer and keeps it only if it is two capital letters.
- Mode: `uci nmb.network.wifi_country_code` (`/etc/config/nmb`, image default `auto`). With
  `auto`, `wireless.<first wifi-device>.country` is set to the GeoIP country only when all of
  these hold: it differs from the current value, the same answer came twice in a row (the second
  lookup is 10 min later), and there was no change in the last 24 h. One uci commit, so the flash
  is written only on a real change. Any other mode (a CC) is never touched. If the radio is not
  disabled, `wifi up RADIO` is run.
- State for nmbd: `/var/run/nmb-geo` (tmpfs, 0644), with the lines mode/geo/kernel/effective/checked.
  `kernel` is the global domain from `iw reg get`. `effective` is the radio's uci country, or the
  kernel's if the radio has none. nmbd (router build) reads it (max 256 B; codes only) into the
  status record as `wifi_country_mode`, `geo_country`, `reg_kernel` and `reg_effective`. So
  `nmbd --status` and every view of the status record (the summary) show them.
- Lookup schedule: 60 s after start, then every 24 h. On a failure or an unconfirmed answer it
  retries every 10 min.

### Debug summary (`nmb-ramdata debug`, after the daily snapshot)

Release lines, `nmbd --status` (asked as nmb; codes and numbers), the geo state, memory, space,
and the last 80 NMB log lines without time stamps. IPv4, IPv6, MAC and e-mail addresses are
redacted. The file is capped at 32 KiB and kept at `/etc/nmb-snap/debug.txt` (root 0600 in a
0700 folder; in the sysupgrade keep list via `/etc/nmb-snap/`). It is written once a day at
most, and only when it differs in more than its digits. Flash budget: at most one 32 KiB file a
day, on top of the 128 KiB snapshot. If a vfat stick is mounted at /mnt/nmb-data, a copy goes
to `/mnt/nmb-data/nmb-debug.txt` (vfat has no links, so root may write a fixed name there).

### Snapshot rotation cap

`do_snapshot` no longer refuses an archive over 128 KiB. Outages, usage and every other non-ring
file are always kept. The results ring slots (`results.NN.jsonl`) are added newest first (by
mtime) while tar's estimated size fits. The oldest slots are left out of the snapshot (not out of
the store) and named in a `daemon.notice` line. If the real archive is still over the cap, the
oldest kept slot is dropped and tar runs again. The ring has slots, not months: "oldest months
first" means the oldest slots first. Only if the non-results files alone pass the cap is the
snapshot refused (logged).

### Security review (RTGAPS)

- The GeoIP answer is untrusted: it is fetched as nmb, not root, over TLS with the certificate
  checked, capped at 8 bytes and kept only if it matches `[A-Z][A-Z]`. It reaches uci only as
  that checked value, in a quoted `uci set` argument. Nothing else from the network reaches root
  or the flash. A forged country (TLS broken or the service lying) can choose only a valid
  regulatory domain, at most once a day, after it is seen twice. The station-only radio limits
  the harm. Python used plain HTTP.
- The state file is written by root in /var/run (tmp then rename); nmb cannot write there. nmbd
  reads it bounded and validated.
- Debug summary: root writes only into its own 0700 folder and the stick's vfat root. The status
  text comes from nmbd as nmb and is capped and redacted. Log lines are redacted. No secrets are
  in it: nmb-wifi never logs SSIDs or keys.
- Snapshot rotation: names come from the existing pattern (no content is read by root); `ls -ln`
  reads metadata only. Tar still runs as nmb.

### Clock after a late WAN (bug found on the board 2026-12-06)

After a boot where the WAN lease came late, sysntpd never set the clock. It stayed on the build
date for more than 4 minutes after the lease, and a one-shot `ntpd -q` fixed it. Fix:
`/etc/hotplug.d/iface/55-nmb-ntp`. On ifup/ifupdate of wan or lan, while
/var/run/nmb-ntp-synced is missing, it restarts sysntpd (at most once per 30 s, no flash write).
busybox ntpd then resolves its servers again and steps the clock. Its `-S` hook (90-nmbd) writes
the marker, so nmbd's clock state turns synced. Tested in router:hotplug (ntp-kick-cases.sh).
Not yet seen on the board.

### Open

- The rotation and the debug summary were tested on the host with fakes, not yet on the board.
  The GeoIP path needs the flashed image (uclient-fetch is not on the stock-based box).
- The web settings page has no field yet for `nmb.network.wifi_country_code`. It is set with
  uci over ssh.
