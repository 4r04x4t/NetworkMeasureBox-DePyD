# NMB on the TP-Link TL-WR1043ND v1

For the owner of a TP-Link TL-WR1043ND v1 running the NMB image: what the router measures, how to reach
it, what it keeps, and where its limits are. Written 2026-12-06 after the first flash of the NMB image
(image `f49d4093…4bda8`, nmbd `4d598368`). English only until P-12.

## 1. What the router does

The NMB image turns the router into a measuring box, not a home router:

- **Pings every 0.5 s** to 4 targets, stored as minute summaries, and **outage records** (start, end,
  cause). A short line drop shows as an outage; a reboot of the router itself does not.
- **Speed tests** when started from the web page or with `nmbd --speedtest` (as root over SSH).
- **Server name and location** of every speed test are stored and shown (since SRVLOC, 2026-12-05).
- **Web page** on port 8080 and **SSH** on port 22.

The router no longer hands out addresses. All four yellow LAN ports and the blue WAN port ask the network
they are plugged into for an address, the way a computer does.

## 2. How to reach it

| Plugged into | Address | How |
| :--- | :--- | :--- |
| The home router, by the **blue WAN port** | the address the home router gives it (for example `192.168.8.161`) | `http://<address>:8080` from any device on the home network; SSH `root@<address>` with the owner's key |
| The home router, by a **yellow LAN port** | the address the home router gives it | the same |
| Only a PC, by cable, no home router | always `192.168.243.1` | give the PC the fixed address `192.168.243.2`, mask `255.255.255.0`, then `http://192.168.243.1:8080` |

- The web page has **no user name, only a password**. It is set as root over SSH: `nmbd --web-password`,
  then type it (it is not shown).
- From the WAN side, ports 8080 and 22 are open **only to the private network the WAN got its address from**
  (an RFC 1918 network such as `192.168.8.0/24`), never to the internet. SSH accepts keys only.
- Use `http://`, not `https://`. The router has no HTTPS; a browser that switches to `https://` on its own
  shows an error.

## 3. LAN passthrough

The four yellow LAN ports are one group on the router's switch chip. A device on another LAN port gets
its address straight from the home router, as if it were plugged into the home router. The chip does this
in hardware: the router's processor never sees that traffic, so NMB cannot count it, and the traffic gate
cannot hold back a speed test while a device behind the router is downloading. (On the Pi or a PC, LAN
passthrough is a software bridge, and the traffic is counted.)

## 4. What it keeps, and where

There is no USB stick needed. Data lives in RAM (1.5 MiB) and a small copy is kept in flash.

| What | Where | Survives a reboot | Survives a power cut |
| :--- | :--- | :--- | :--- |
| Settings, web password | `/etc/nmb` in flash | yes | yes |
| Results, outages, usage | RAM, copied to `/etc/nmb-snap/data.tar` (at most 128 KiB) once a day and at a clean shutdown | yes | up to the last copy |
| Minute summaries (`pm-*`) | RAM only, newest 48 kept | no | no |

- Shut down cleanly before pulling the plug: `ssh root@<address> poweroff`, wait about 20 s.
- To save a copy right now: `ssh root@<address> /usr/libexec/nmb-ramdata snapshot`.
- If a USB stick formatted FAT32 is plugged in at boot, NMB uses it instead of RAM.
- Not yet done: when the copy would pass 128 KiB, the oldest results months must be dropped (package
  RTGAPS); until then the copy is refused and a warning is logged.

## 5. Speed test engines on this router

| Engine | On the router | Why |
| :--- | :--- | :--- |
| iPerf3 | yes | plain TCP to the iPerf3 servers in the settings |
| LibreSpeed | yes, when a person starts a test (web page or `nmb-speedtest`) and `librespeed` is in speedtest.mixed_engines, after the iPerf3 servers when `iperf3` is in it too; not in the schedule | plain HTTP only: the 8 bundled servers that answer over HTTP (Clouvider London, Frankfurt, Amsterdam, Atlanta, Los Angeles; CESNET and Turris Prague; SOX Belgrade; probed 2026-12-06) or the owner's own servers in the settings (`librespeed_servers`); the public list is HTTPS and is not fetched |
| Cloudflare | no: removed on the router (2026-12-08): over TLS the 400 MHz CPU reaches only about 8 Mbit/s, so the result says nothing of the line | `cloudflare` in speedtest.mixed_engines is ignored (log line `speed_engines_ignored`) |
| fast.com (Netflix) | no: removed on the router, as Cloudflare | `fastcom` is ignored as well |
| RTR (netztest.at) | no | needs HTTPS |
| Ookla (Speedtest.net) | no | Ookla publishes no program for MIPS |


HTTPS is not built into the router's `nmbd`: Go's TLS needs about 32 MB of memory on MIPS, more than the
whole router has.

### Memory and the number of streams

The router has 24.9 MB of RAM for Linux and no swap; with NMB idle, about 6.7 MB is free for use
(`MemAvailable`). A speed test's TCP buffers live in the kernel, not in `nmbd`, and grow with the
speed: on 2026-12-06 an iPerf3 test with 2 streams took the last memory and the watchdog reset the
router. `nmbd` now watches `MemAvailable` itself (package RTMEM):

- below **5 MiB** a test does not start;
- each stream beyond the first needs **2 MiB more**: at the idle 6.7 MB only **1 stream** runs, 2 streams
  need 7 MiB, so `[iperf] parallel = 2` is cut to 1 on a normal router;
- below **3 MiB** during a test the test is stopped.

A refused or stopped test is stored with the reason **"stopped: router memory low"** (`memory_low`);
what was measured before the stop is kept. **Safe setting: `parallel = 1`.** LibreSpeed uses its own
stream count; it is refused and stopped by the same figures.

## 6. The speed limit of this router

The TL-WR1043ND v1 has one MIPS 24Kc core at 400 MHz (Atheros AR9132) and no offload for TCP. When the
router itself measures, every byte passes through that core, so it **cannot measure 1 Gbit/s**. Expect
about 100–200 Mbit/s at most, whatever the line can do. OpenWrt's own tools reach about the same on this
board; it is the hardware, not the language.

- A result taken while the router's processor was full is marked **"limited by the box (CPU)"** (being
  added), so it is never read as the speed of the line.
- LibreSpeed: when the router reads about 7 MB in the first 1.5 s and then almost nothing (the router,
  not the line, stalled: seen on 2026-12-08, nmbd at 100 % CPU), the download is not kept: reason
  **`device_stalled`**, the row is `partial` (package RTDONE). The same code measured 48.2 Mbit/s down and
  46.9 Mbit/s up a few minutes later.

### Command line and history (package RTDONE)

`nmb` is a busybox command for root over SSH; it starts no second Go process:

```sh
nmb status                     # nmbd running?, last probe minute per target, open outage, memory
nmb results 20                 # the newest speed test rows
nmb outages                    # the newest outages
nmb speedtest run              # a speed test (nmb-speedtest), waits for its result
nmb settings show              # the settings nmb may change
nmb settings set speedtest.mixed_engines iperf3,librespeed   # checked, nmb.conf.cli-bak, nmbd restart
nmb web-password               # stops nmbd, sets the password, starts nmbd
```

The web page **History** (`/history`) draws the ping round trip and loss per 5 minutes (day) or 30 minutes
(week) from the minute files, the speed results per engine and the outages. The router keeps only the last
48 hours of minutes, so the week chart of ping has at most two days.
- The switch chip passes 1 Gbit/s between ports, but only in hardware (section 3); NMB cannot measure it.

**To measure a 1 Gbit/s line:** use the Raspberry Pi 4 or a PC with the general build (900+ Mbit/s
measured on 2026-12-05), or a stronger OpenWrt router with a multi-core ARM and at least 256–512 MB of RAM,
which can run the general build. See the recommended routers in the Python repository's
`docs/ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md`, section 1.4.

## 7. What the router does not have (yet)

The router's web page is smaller than the general one; it is being rebuilt from the general Web UI with
only the pages the router can serve (package RTUI). The full comparison of general and router functions,
with what can fit and what cannot, is written by package RTPARITY in `docs/router-parity.md`.

Not on the router because of memory or flash: the SQLite database, the Telegram bot (for now), the
ad blocker (the router no longer runs a DHCP/DNS server), Ookla, HTTPS inside `nmbd`.

## 8. Flashing and the way back

### From the web page (page **System**, RTUI2)

1. Choose the NMB sysupgrade image (`...-sysupgrade.bin`) and its signature file (`...-sysupgrade.bin.sig`,
   made with the NMB image key). An image without a valid signature is refused; so is an image
   `sysupgrade -T` refuses (another board or format).
2. Give the password and press **Check and upload**. The router stops `nmb-fetch` and `nmb-geo` and drops
   its page cache. With the data stick mounted the image goes to the stick; without it the image must fit
   in RAM: the router refuses (**not enough memory**) unless free memory is at least the image size plus
   1.5 MB, and stops the upload if free memory falls under 1 MB. Every refusal or failure puts the stopped
   services back.
3. The page shows the image's OpenWrt version and its SHA-256: compare it with the `SHA256SUMS` of the
   build. Give the password again and press **Flash this image now**. The router stops `nmbd`, and
   `sysupgrade` writes the image keeping the settings (`/etc/nmb`, the data stick's files are untouched).
   Not confirmed within 10 minutes, the update is dropped.

What it cannot do: on the idle router (about 5.8 MB free) a 6.7 MB image does **not** fit in RAM, so
without a data stick the page will normally refuse; use a stick or flash over SSH as below. It cannot
check that the image is newer, and it cannot undo a flash: the way back is the next section.

### Factory reset (page **System**)

Press **Factory reset…**, type `RESET` and the password. The router runs `firstboot -y` and reboots:
**every setting, the measurement results on the router, the web password and the SSH key are lost**; it
starts as if newly flashed (section 9 says how to reach it then). The data stick's files are not erased.

### Over SSH

- Going back to official OpenWrt 22.03.7: [router-way-back.md](router-way-back.md).
- Before any flash, stop `nmbd` and free memory: the router has about 25 MB of RAM, and a 6.4 MB image in
  `/tmp` ran it out of memory once on 2026-12-06 (nothing was flashed; the second try worked).
- Backups of every flash part, including `art` (the radio calibration), are kept off the router; never
  flash without them.

## 9. The buttons: Reset and failsafe

The NMB image keeps OpenWrt's reset button handler (`/etc/rc.button/reset`). The **Reset** button is the
small hole on the back; press it with a pin.

### While the router is running

| Press | What happens |
| :--- | :--- |
| Shorter than 1 s, then release | **Restart.** Settings and the daily data copy stay; the minute summaries in RAM are lost. |
| 1–4 s, then release | Nothing. |
| **5 s or longer**, then release | **Factory reset**, then restart. The writable flash (overlay) is wiped. |

A factory reset deletes everything the router stored: NMB's settings (`/etc/nmb`), the web password, the
daily data copy (`/etc/nmb-snap`, so results and outages are gone) and every other change. The NMB image
itself stays: after the reset `nmbd` runs with the image's own defaults, as a measuring client that asks
the network for an address, reachable at `192.168.243.1` by cable, with the web page off until a password
is set over SSH (`nmbd --web-password`). The owner's SSH key is part of the image, so SSH still works.

Before a factory reset on purpose, save the data:

```sh
ssh root@<address> /usr/libexec/nmb-ramdata snapshot
scp -O root@<address>:/etc/nmb-snap/data.tar .
```

### Failsafe mode (when the settings lock you out)

1. Unplug the power and plug it back in.
2. When the **SYS light starts blinking** (about 10–15 s in), press Reset briefly once. The light then
   blinks fast.
3. The router comes up at **`192.168.1.1`** with a minimal system: none of the stored settings are loaded,
   and SSH works without a password.
4. Give the PC the fixed address `192.168.1.2`, mask `255.255.255.0`, on the cable, and `ssh root@192.168.1.1`.
5. Then either:
   - repair: `mount_root`, fix the file under `/etc`, `reboot`;
   - wipe all settings: `firstboot && reboot` (same as a factory reset);
   - go back to official OpenWrt: [router-way-back.md](router-way-back.md).

### The QSS/WPS button

The QSS (WPS) button on the front joins Wi-Fi devices by push button. In the measuring-client image the
radio is off, so it does nothing; it does not affect NMB.
