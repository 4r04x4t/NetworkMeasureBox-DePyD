# RT-1043c2 notes: first real run of the QEMU system runner (malta/be)

Package RT-1043c2, branch `pkg/RT-1043c2` from main `8755a5c`. Written 2026-11-19. Follows RT-1043c
(`docs/briefs/RT-1043c-notes.md`); assets from I-11 (branch `pkg/I-11`, commit `c101802`).

Nothing was flashed, no router was touched, no guest had a network (`-nic none`). One guest at a time under
`flock ~/nmb-work/qemu.lock`; every guest at most 64 MiB; `nice -n 10`, `GOMAXPROCS=2`.

## Inputs

| Input | Value |
| :--- | :--- |
| Image | `openwrt-22.03.7-malta-be-vmlinux-initramfs.elf`, 20,802,400 B, sha256 `47a80b289d53541eb9a283041487de68efd9508e49dd75099068f54070ac33b7` (I-11 record; the runner checked it before every run: `system:image ok`) |
| Package | `nmbd_0.0.0~git8755a5c03d82_mips_24kc.ipk`, 672,868 B, sha256 `f821a1d25030e0ac4581753f09733ae832d8549fc03943a94248977a9e8ec9bd`, built here by `tools/router/build.sh --no-test` from `8755a5c` (stripped nmbd 1,835,199 B, xz 494,636 B; unsigned) |
| Stand-in for a long-running static nmbd | `sleeper`, a 15-line Go program (prints its PID and UID, then sleeps), built `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 -trimpath -ldflags '-s -w'`, static, 1,507,511 B, sha256 `0ddcd9c0a5b96a652492e571e8f23895ef9d882d54c1c1915181399e7d0152fa`. Scratch only, not committed. Reason: main's nmbd has no mode that stays alive (see "nmbd --daemon") |

## Runs (PC, x86-64 WSL2, qemu-system-mips)

| Run | Runner | RAM | Result | Wall |
| :--- | :--- | :--- | :--- | :--- |
| 1 | main's runner | 32 MiB | boot FAILED: `Kernel panic - not syncing: write error` at 11.08 s; QEMU stayed up halted; runner waited the full boot and stop timeouts | over 8 min |
| 2 | main's runner | 64 MiB | boot ok; ipk FAILED: the base64 console transfer ran at about 195 B/s (900 KB of base64, about 77 min); free FAILED (guest busy); stop FAILED (guest stopped by PID after the timeout) | over 20 min |
| 3 | fixed ipk route only | 64 MiB | ipk, opkg ok; procd "ok" was **false** (see bug 3); rss FAILED, fw FAILED | 162 s |
| 4 | this branch (all fixes) | 64 MiB | image, boot, ipk, opkg, free, stop ok; procd FAILED (true result, see below) | 272 s, qemu+runner max RSS 483,680 KB |
| 5 | this branch | 32 MiB | `guest halted: Kernel panic - not syncing: write error`, boot FAILED, stop FAILED (stopped by PID, not powered off) | 11 s |
| B1, B2 | scratch driver (same QEMU arguments, files on a raw IDE disk) | 64 MiB | the ujail experiments below; both guests powered off by themselves | about 4 and 10 min |

Note on the load rule: the ipk build and runs 1 and 2 were started while `pgrep -x -f 'bash tools/gate.sh' | wc -l`
was 3 (my wait loops were wrong: one timed out and carried on, one checked once and was not chained). Runs 3, 4, B1, B2
waited for a count below 3; run 5 checked once (count below 3) before starting.

### 32 MiB does not boot; 64 MiB used

The kernel reports `Memory: 10740K/32764K available (... 11496K init ...)` and panics while unpacking the 20 MB
initramfs (`write error`). The initramfs keeps the whole root file system in RAM; the device runs squashfs from
flash, so it is not a statement about the WR1043ND. Raised to 64 MiB (the next step), which boots:
`Memory: 43196K/65532K available`.

### Steps (run 4, guest output)

| Step | Result | Guest output |
| :--- | :--- | :--- |
| boot | ok | `OpenWrt 22.03.7, r20341-591b7e93d3`, BusyBox v1.35.0 prompt |
| free | ok | `Mem: 54692 total, 9972 used, 26456 free, 16800 shared, 18264 buff/cache, 25988 available`; `MemTotal: 54692 kB`, `MemAvailable: 25836 kB` (at 64 MiB, with the 20 MB initramfs in RAM) |
| ipk | ok | `head -c 672868 /dev/sda`, guest sha256 `f821a1d25030e0ac4581753f09733ae832d8549fc03943a94248977a9e8ec9bd` equals the PC's |
| opkg install | ok | `Installing nmbd (0.0.0~git8755a5c03d82) to root...`, `Configuring nmbd.`, exit 0; user `uid=372(nmb) gid=372(nmb)` created (B1) |
| procd start | FAILED | `/etc/init.d/nmbd start` exit 0, but the nmbd PIDs are not stable over 6 s: procd respawns a jail that fails (below) |
| rss | not run | (procd failed) |
| fw4 include | not run in run 4; FAILED in run 3 | run 3: `The fw4 firewall does not appear to be loaded.` In B2, after `fw4 restart` (exit 0) `fw4 reload` exits 0 and `nft list tables` shows only `table inet fw4`: **the package ships no nftables include** (`opkg files nmbd`: `/usr/sbin/nmbd`, `/etc/capabilities/nmbd.json`, `/etc/init.d/nmbd`, `/etc/seccomp/nmbd.json`) |
| power off | ok | `reboot: Power down`; QEMU ended by itself |

## B1: ujail and a static binary (decisive)

Every variant ran in the real 22.03.7 kernel (5.10.221) with procd and `/sbin/ujail` of the image. "Sleeper" is the
static stand-in installed as `/usr/sbin/nmbd`. Fields from `/proc/<pid>/status`; capabilities from
`/etc/capabilities/nmbd.json` (`CAP_NET_RAW` in every set, bit 13 = `0x2000`).

| Variant | Program | Jail line | Seccomp param | Result (logread / status) |
| :--- | :--- | :--- | :--- | :--- |
| A | nmbd | `procd_add_jail nmbd log requirejail` + mounts (current) | yes | not running, exit 255: `jail: failed to load the .dynamic section from /usr/sbin/nmbd`, `jail: failed to load dependencies` |
| B | sleeper | current | yes | same as A, exit 255 |
| C | sleeper | `procd_add_jail nmbd requirejail` (no log, no mounts) | yes | not running, exit 1: `jail: failed to add preload-lib to env` (procd's seccomp is an LD_PRELOAD library; a static binary cannot load it) |
| G | sleeper | current (log + mounts) | no | exit 255, `.dynamic section` error as A |
| F | sleeper | no log, no mounts | no | **runs**. Program: `Uid 372 372 372 372`, `CapPrm/CapEff 0000000000002000`, `NoNewPrivs 1`, `Seccomp 0`, VmRSS 1,576 kB, PPid = ujail. ujail itself: Uid 0, CapEff `000001ffffffffff`, VmRSS 1,060 kB. Namespaces equal to the host's (mnt, pid, net, ipc, uts) |
| D / H | sleeper | none | yes (D) / no (H) | runs, `Uid 372`, but `CapEff 0000000000000000`, `NoNewPrivs 0`, `Seccomp 0`, VmRSS 1,648 / 1,516 kB: without ujail neither the capabilities nor no_new_privs nor seccomp are applied |
| E | nmbd | none | no | started, then `running: false, exit_code: 2`; procd gives up |

Conclusion for fault-hunt B1: **confirmed.** On 22.03.7, ujail cannot start a static binary when the jail has
mounts or `log` (it parses the ELF `.dynamic` section to find libraries) or when procd's seccomp is set (it needs
LD_PRELOAD). The only working jailed form is a bare `procd_add_jail nmbd requirejail` without seccomp, which gives the
user, the capability set and no_new_privs, but no seccomp and no namespaces. Seccomp and any file system isolation must
come another way (for example nmbd installing its own seccomp filter, or a different jail form); that is a design
question for RT-1043a / the owner, not decided here.

### nmbd --daemon

`/usr/sbin/nmbd --daemon` in the guest: `nmbd: flag provided but not defined: -daemon`, exit 2. Main's nmbd has
no mode that stays alive (only `--help`, `--version`). With the current init script procd respawns it and gives up
(`running: false`); variant E shows the same without the jail. The B1 results for a live process were therefore taken
with the stand-in sleeper.

## Runner bugs found by the real run and fixed

All in `tools/router/qemu-system.sh`, the fake `tools/router/qemu-fakes/qemu-system-fake` and
`tools/router/qemu-selftest.sh`. Each new case was seen failing against a copy of the runner without its fix.

| # | Bug (seen in) | Fix | Self-test case(s) | Failed without the fix |
| :--- | :--- | :--- | :--- | :--- |
| 1 | a kernel panic left QEMU up halted; the runner waited the whole boot timeout and then the stop timeout (run 1) | `Kernel panic` or `System halted` on the console ends every wait at once with `guest halted: ...`, and the guest is stopped by PID | system-panic-ends-wait | main's runner, and a copy with the check removed (rc 124 from `timeout 30`) |
| 2 | the package over the console at about 195 B/s (run 2) | the package is a raw IDE disk (copy padded to 512-byte sectors, `snapshot=on`), read with `head -c SIZE /dev/sda` | system-ipk-by-disk, system-ipk-disk-padded-size-kept, system-ipk-disk-sector-multiple (and the existing ipk/corrupt cases now use the disk) | main's runner; a copy without the padding |
| 3 | `procd` passed on one `pidof` 3 s after start, which found PIDs of a jail procd was respawning (run 3: `1180 1179 1156`, gone at the next step) | the PIDs must be the same at two looks 6 s apart | system-procd-respawn-seen | a copy with the second look removed |
| 4 | `rss` read `/proc/$(pidof nmbd)/status`, a bad path with several PIDs (run 3: `grep: /proc//status`) | VmRSS of every nmbd PID; the largest is reported | system-rss-several-pids | a copy reporting the first line |
| 5 | `fw4 reload` exits 1 when fw4 is not loaded yet, as in the malta guest (run 3) | `fw4 restart` | system-fw-not-loaded-at-boot | a copy with `reload` |

`tools/router/qemu-selftest.sh`: 36 of 36 cases pass (29 before this package). `shellcheck` of the three files: exit 0.

## Never ran

- 32 MiB guest to the prompt (does not fit the initramfs; see above). No figure here is a WR1043ND figure.
- nmbd RSS under procd (procd step fails); the stand-in's figures are in the B1 table.
- The fw4 include in a guest: the package has none to test.
- The ipk route on the router (dropped by owner decision; used here only as a smoke test inside the initramfs).
- Signature checks of the image (I-11 open item).

## Open

1. RT-1043a (or a new package): the init script cannot work on 22.03.7 as written (B1). Choose how seccomp and file
   system isolation are applied to a static nmbd; the bare `procd_add_jail nmbd requirejail` without the seccomp
   param is the only jailed form seen working.
2. nmbd needs a mode that stays alive (`--daemon` or other) before procd can supervise it.
3. The package ships no fw4 include; the `system:fw` step will fail until one exists (or the step is dropped).
4. Variant E showed one sample `Uid 0` for an nmbd PID at 8 s (while procd was respawning the failing program); not
   understood, not repeated.
