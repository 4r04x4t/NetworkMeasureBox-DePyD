# Notes RT-1043u: uplink configuration of the NMB image

Notes of the implement steps of brief `docs/briefs/RT-1043u.md`, one part per sub-package (its section 12).

## Part RT-1043u1: first boot and firewall

Written 2026-11-21 on branch `pkg/RT-1043u1` from `int/2` (`80af6d2`: main with the accepted image recipe
`pkg/RT-1043a3-3` and the daemon core). Requirements U-R01 to U-R15 (U-R03 and U-R13 for their first-boot
parts). **Nothing was flashed, no router was touched, nothing ran on a device.** The owner questions Q-U1 to
Q-U4 were not answered: the brief's defaults are in force (WAN port a second wired uplink with ssh closed; ssh
from the Wi-Fi side from private and link-local sources only; the stock time servers; Wi-Fi before mobile).

### Files

| File | What |
| :--- | :--- |
| `tools/router/image-files/etc/uci-defaults/91-nmb-uplink` | new: the interfaces of brief 4.2, the firewall of 4.5, `wpad` switched off; marker `system.nmb.uplink` |
| `tools/router/image-files/etc/uci-defaults/90-nmb-identity` | the batch that made `mob` and `wwan` and the batch that put both into zone `wan` are gone, with their read-backs; the head comment says so. Nothing else of the script changed |
| `tools/router/uplink-cases.sh`, `uplink-fw-cases.sh`, `uplink-walk-cases.sh` | the cases (6.1), run inside the copy of the 22.03.7 rootfs under the image's own uci: the helpers and the interface cases, the firewall cases and the print, the walks |
| `tools/router/uplink-first-boot.want` | what a first boot must leave: `uci show` of network, firewall, system, dropbear (254 lines) |
| `tools/router/fw-render.golden` | what the image's fw4 prints for that firewall with no ubus (266 lines, the whole print) |
| `tools/router/fw-netns.sh`, `fw-netns.want` | 6.2 "as enforced": the print loaded with the PC's nft into a private network namespace, and the matrix it must give (97 lines) |
| `tools/router/uplink-selftest.sh` | the uplink part of `hotplug-selftest.sh` (sourced by it): the PC side and the planted scripts |
| `tools/router/hotplug-selftest.sh`, `firstboot-cases.sh`, `firstboot-repair-cases.sh` | the uplink part called; the first-boot cases follow the moved lines (below) |
| `tools/router/build.sh` | step `router:fw-netns` (needs no rootfs); the text of `router:hotplug` |

### What 91-nmb-uplink does, in its order

1. **One read of the markers** (`uci -q show system`, which must succeed and show a `system` section). With
   `system.nmb.uplink='1'` the script ends there with status 0: that read is its only uci call, so the owner's
   later settings are never written again. Without both markers of `90-nmb-identity` it ends unfinished and
   changes nothing (below, "Where the brief and the base disagree").
2. **Reads from flash** (after `uci commit network` and `firewall`, as 90 does for changes other scripts left
   waiting): `network.lan.device` must be a name (`[A-Za-z0-9_.-]`), not `wlan0` or `mob0`; the firewall must
   have a zone `lan`. Otherwise nothing is changed. `network.wan`, `network.wan6`, the zone `wan` and
   `network.lanfix` are each used only when they are there.
3. **The firewall, one batch with its commit, before the interfaces** (so that an uplink interface never
   exists without its zone). Zone `lan`: `input` and `output` written as ACCEPT, `lan6` and the device added to
   its lists, `forward` REJECT; nothing is taken from it. Zone `wan`: REJECT, `masq` and `mtu_fix` deleted, its
   device added, and `mob`/`wwan` taken out of its list (an image of a3-3 put them there). The zones `wwan`
   (`firewall.nmb_wwan`, device `wlan0`) and `mob` (`firewall.nmb_mob`, device `mob0`). Every `forwarding`
   section and the stock rules `Allow-IPSec-ESP`, `Allow-ISAKMP`, `Allow-ICMPv6-Forward` deleted (found by
   name, from the highest index down). Five helper rules for `wwan` and five for `mob` (copies of the stock
   rules of `wan`: the case `helper-rules` compares each with its stock rule), and the two ssh rules of `wwan`.
4. **The interfaces, one batch with its commit:** the lines of brief 4.2.
5. **`/etc/init.d/wpad disable`**, then no `/etc/rc.d/S??wpad` may be left.
6. **The marker**, committed and read back from flash.

Each batch is read back from flash (`nmb_put`: nothing of that file may wait in `/tmp/.uci`; every `set` line
of the batch must show, every `add_list` value must be in its list; then the deletions are asked for one by
one). Every end without the marker goes through `nmb_end`: one line, `logger -t nmb-uplink "not finished, the
next boot tries again: <why>"`, status 1, and the script stays in `/etc/uci-defaults`. Every step can be done
again: the own sections are set whole again, the rules are deleted and made anew.

**The order inside the firewall batch is the safety argument**, and the line walk (below) checks it after
every line:

- zone `lan` is only added to, and its `input` is written as ACCEPT before anything else;
- a new zone gets `input REJECT` before it gets its `name`: fw4 skips a zone without a name (seen: `[!] Section
  nmb_mob option 'name' is mandatory but not set`, the rest of the ruleset is printed);
- a rule gets its source zone last: without `src` fw4 makes it a rule of the unit's own output (seen: the
  ssh rule without `src` is printed in chain `output`), which accepts anyway;
- a rule that is made again is deleted whole first, so a cut leaves it missing (closed), never half.

The helper functions (`nmb_line`, `nmb_name_ok`, `nmb_flash`, `nmb_end`) are written again in 91, about 30
lines equal to those of 90: each script is sourced in a subshell of its own and 90 is removed when it is done,
and a shared file would have been one more thing that can be missing at boot. Tag and texts differ.

### Where the brief and the current base disagree, and what was chosen

The brief was written against the `90-nmb-identity` of `f5b03d4`; the base has the script of the later rounds
(notes RT-1043a3, 2026-11-20 and 2026-11-21). Its rules were kept as they are.

| Point | Brief | Base | Chosen |
| :--- | :--- | :--- | :--- |
| When 91 runs | "after 90", guarded by its own marker | 90 can end unfinished and stay (a guessed bridge name never marks anything and never touches `lan`) | 91 changes nothing until both markers of 90 are set, and says so in the log. A unit on which 90 never finishes keeps the stock firewall and gets no uplink interface; its cable side is what 90 left |
| Empty `network.lan.device` | 6.1: "no `lan6`, zone `lan` gets no `device`, the script still ends with exit 0" | at a first boot 90 does not finish without the name, so 91 never sees that state then; it can only come from a hand edit after 90 was done | 91 makes no guess and does not finish half: nothing is changed, one log line, the next boot tries again (case `no-lan-device-nothing-changed`). The brief's case would have marked a configuration without `lan6` and without the zone's device as done for good |
| `lanfix` | 91 sets its metric | with both markers set the owner may have removed `lanfix`; 90 leaves that alone | the metric is set only when the section is there; 91 never makes or repairs `lanfix` |
| Comment of 90 and TFTP (F-6) | "comment corrected" in the u1 row | already done in the base (`no network recovery in its bootloader`; the recipe's self-test refuses the word in `/etc`) | nothing to do |
| `fw-render` golden | the chains `input*`, `forward*`, `srcnat` | - | the whole print is the golden (a superset: it also pins `output*`, the reject chains and the mangle chains) |
| Order of the two steps | network (4.2) before firewall (4.5) in the text | - | firewall first: a kill between the two then leaves zones without interfaces, not interfaces without zones (plant `interfaces-first`) |
| 6.1 "the script and 90 are deleted after their run" | - | - | checked (`first-boot-exact`: both gone) |

Not in the brief, added: `del_list` of `mob` and `wwan` from zone `wan` (case `from-an-a3-3-configuration`); the
refusal of a LAN device named `wlan0` or `mob0`, and of a WAN device equal to the LAN device (then zone `wan`
gets no device); the supplicant's stop link `K21wpad` goes with the start link (that is what the image's
`disable` does).

### Cases changed in existing files, and why

Only what follows from the moved lines; no case was removed and no plant's rule changed.

| Where | Change | Why |
| :--- | :--- | :--- |
| `firstboot-cases.sh` `converged` | was: `mob` DHCP metric 20, `wwan` DHCP metric 30, zone `wan` = `wan wan6 mob wwan`. Now: **no** `network.mob`, **no** `network.wwan`, zone `wan` = `wan wan6` | 90 no longer makes them; the predicate now asks that it leaves them alone. Every case that ends in `converged` is as strict as before on `lan`, `lanfix`, the zone `lan`, the markers and the script |
| `firstboot-cases.sh` `owner` | `set network.mob.metric='5'` became `set network.wan.metric='5'` | there is no `mob` after 90 alone; the owner's metric is now set on an interface that exists. The owner's `mob` metric after 91 is in `runs-once-marker` |
| `firstboot-repair-cases.sh` `lanfix_only` | `boot fail '/network.mob=interface'` became `boot fail "/network.lan.proto='dhcp'"` | the state meant ("lanfix is there and marked, lan still has the stock address") was reached by failing the `mob` batch, which is gone; failing the `lan` batch gives the same state (seen: the cases `stock-address-not-removed-while-lanfix-has-no-netmask` and `guessed-name-with-a-complete-lanfix-keeps-the-stock-address` check it before they boot) |
| `firstboot-repair-cases.sh` `c_repair_tail`, cut 5 | `static_on_lan && [ -z "$(net mob)" ]` became `static_on_lan` | the second half asked that the tail after the `lanfix` section (`mob`, `wwan`) was cut off; after 90 alone nothing follows that section any more, so the test was always true. Cuts 0 to 4 are unchanged |

The first boot of 90 alone now makes 17 uci calls (was 23); with both markers set 1, as before.

### Tests

"Plant" is a copy of `91-nmb-uplink` with one rule dropped or turned, made by the self-test at every run; it
must fail exactly the cases named for it, and where a ruleset is printed for it, break exactly the rules and
change exactly the matrix lines named (`planted_uplink`). A plant that changes nothing ends the self-test.

**In the rootfs copy** (`uplink-cases.sh`; both scripts the way `/etc/init.d/boot` runs them; the stock
configuration is what the image's `config_generate` writes for `tplink,tl-wr1043nd-v1` with IPv6, so with
`wan6` and the ULA setting):

| Req | Case | Plant(s) |
| :--- | :--- | :--- |
| all | `first-boot-exact`: one boot with both scripts leaves exactly `uplink-first-boot.want`, both scripts gone, nothing waiting, no log line | `lan-metric-left-out` |
| U-R01 | `runs-once-marker`: the owner's settings (static `lan`, `mob` metric 5, another `lanfix` address, `lan6` deleted, zone `mob` ACCEPT, one more ssh source, a helper rule deleted, `wpad` enabled again), then both scripts brought again: nothing changes, 2 uci calls (one per script) | `guard-removed` |
| U-R01 | `untouched-until-identity-is-done`: no bridge name, a guessed name, 90 stopped before its marker: nothing of 91 is there, 91 is kept, one log line; then one boot does all. And the last call of 90 failing (its marker is in flash): 91 does everything in that boot | `identity-gate-removed`, `no-log-line` |
| U-R01 | `no-lan-device-nothing-changed` | `lan-device-not-asked`, `no-log-line` |
| U-R02 | `lan-metric-and-lan6` | `lan-metric-left-out` |
| U-R03 | `lanfix-kept-metric-900` (what 90 made, metric 900, no gateway, no name server, six lines) | `lanfix-metric-left-out` |
| U-R04 | `wan-stock-metric-20` (also the six stock rules of `wan`, in their places); `board-without-wan` | `wan-metric-left-out`; `wan-not-asked`; `ssh-from-wan` (render and matrix) |
| U-R05 | `wwan-metric-30-wwan6-on-wlan0` | `wwan6-device-removed` |
| U-R06 | `mob-on-mob0-metric-40` | `mob-device-removed` |
| U-R07 | `metric-order` (lan < wan < wwan < mob < lanfix, IPv4 and IPv6 twins) | `mob-below-wwan` |
| U-R08 | `nothing-forwarded` (no `forwarding`, no `masq`, `mtu_fix`, no stock forward rule, no rule with a destination zone, every zone `forward REJECT`, no ULA prefix) | `forwarding-kept`, `masq-kept` |
| U-R09 | `input-policy` | `mob-input-accept`, `default-input-reject` |
| U-R10 | `zones-name-their-devices` | `mob-zone-without-device`, `default-input-reject` |
| U-R11 | `ssh-rules-wwan-only` (exactly two sections with port 22, each by its whole text; no rule from `wan` or `mob` with a port but UDP 68 and 546; no rule from any zone) | `ssh-from-mob`, `ssh-from-wan`, `ssh-from-any`, `ssh-source-list-removed` |
| U-R12 | `helper-rules` (five for each zone, each equal to its stock rule but for section, name and zone) | `helper-removed`, `ssh-from-mob` |
| U-R13 | `dropbear-untouched` (the image's file byte for byte; its five lines) | `dropbear-interface` |
| U-R14 | `resolver-untouched` (no resolver file written, the link of `/etc/resolv.conf` as it was, no `peerdns`, `dns_metric`, `dns` option); on the PC `resolver-text` over `image-files/` | `resolver-written` (both) |
| U-R15 | `ntp-stock` (the section equals the stock one, `enable_server '0'`) | `ntp-server-on` |
| U-R17 (first boot) | `wpad-off` | `wpad-left-on` |
| - | `from-an-a3-3-configuration` | `old-members-kept` |
| U-R10 | `fw-render-no-warning` (fw4 ends with 0 and prints no `[!]` line) | `bad-option` |

`stock-fixture` has no plant: it asks only that the fixture is the stock state (as `stock-config` of the
first-boot cases). `first-boot-exact`, `untouched-until-identity-is-done` and `board-without-wan` boot both
scripts in one boot, as the device does; the cases that only read the result, and the walks, start from the
files 90 left (made once per copy of the rootfs and checked then) and boot 91 alone: that halves the time, and
`first-boot-exact` and the walks compare both ways' results with the same text.

**The walks** (`uplink-walk-cases.sh`). After every boot that went wrong: `cable_ok` (a fixed address on the
LAN in zone `lan`, zone `lan` and the default policy accept input, the dropbear file is the image's),
`uplinks_closed` (every other named zone rejects input and names nothing of the LAN; a rule of NMB's with a
source zone is whole; an uplink interface is there only with its zone), the script is kept unless all is
done, and the next boot ends with the whole first-boot text.

| Case | What | Plant |
| :--- | :--- | :--- |
| `walk-uplink-fail`, `-silent`, `-kill` | each of the 11 uci calls of 91 fails, does nothing and reports success, or the script is killed before it | `marker-not-read-back` (fail, silent); `interfaces-first` (kill) |
| `walk-uplink-half` | each of the 3 batches does its first half only | `no-read-back` |
| `walk-firewall-batch-lines`, `walk-network-batch-lines` | the 170 and 33 lines of the two batches given to the image's uci one at a time; after each line (171 and 34 states) what uci shows is what a batch cut there leaves, and must pass `cable_ok` and `uplinks_closed`; at the end it is the first-boot text | `zone-named-before-closed`, `rule-source-first`; `lanfix-rewritten` |
| `walk-firewall-batch-cut`, `walk-network-batch-cut` | real boots with the batch cut after N lines (the samples, every 60th and 9th line, all but the commit): kept, not marked, the next boot converges | `no-read-back` |

The run of a planted script takes a walk only at the step the plant goes wrong at (the batch that holds a
given text, cut number 60, a range of lines: `CASE:STEPS` of `uplink-cases.sh`); the script itself is walked
whole. If a range no longer meets the plant's line, the plant passes the case and the self-test fails.

A walk over the calls of 90 inside the two-script boot was written and taken out again: it took two and a
half minutes and showed nothing the three unfinished states of `untouched-until-identity-is-done` do not
show (91 reads two markers and ends); `firstboot-cases.sh` walks 90 itself. A `nocommit` walk as 90 has it
was not written for 91: no plant could fail it, since the boot's own `uci commit` writes what the batch left.

**On the PC** (`uplink-selftest.sh`):

| Req | Check | Plant |
| :--- | :--- | :--- |
| U-R10, U-R12 | `fw-render-equals-golden`: the print equals `fw-render.golden` | every plant with a print must differ from it (`helper-removed` shows nowhere else but in the matrix) |
| U-R08 to U-R11 | `fw-render-rules`: exactly two lines name TCP 22, both in `input_wwan`; `input_mob` and `input_wan` name no TCP; no UDP port but 68 and 546 in the uplink chains; no `masquerade`; no `accept` in a forward chain but the established one; the input chain accepts by policy and jumps to the four zones by their devices; each uplink chain ends in its reject | `ssh-from-mob`, `ssh-from-wan`, `ssh-from-any`, `masq-kept`, `forwarding-kept`, `mob-input-accept`, `mob-zone-without-device`, `default-input-reject` |
| U-R04, U-R08, U-R09, U-R11 | `fw-netns-matrix`: the matrix equals `fw-netns.want` | the same plants, each with the lines it must change |
| the rule above all | `fw-netns-cable-after-every-failed-boot`: every firewall file a failed, killed or cut boot of the walks left (once per new file; the cut walks at the lines that leave a zone without name, zone `lan` without device, a rule without source zone) is printed by fw4 and loaded: the 18 lines of `br-lan` must be those of the wanted matrix | `default-input-reject` (its print closes the cable: seen in its matrix) |

`fw-netns.sh`: four veth pairs, the router ends named `br-lan`, `eth0.2`, `wlan0`, `mob0`, each peer in a
namespace of its own; `nc` listens on TCP 22 and 8080 in the router's namespace. From each peer: both ports
from eight kinds of source (documentation IPv4 standing for a public one, 10/8, 172.16/12, 192.168/16,
169.254/16, documentation IPv6, unique local, link-local), ping over IPv4 and IPv6, and a ping to each other
peer through the router (forwarding switched on in the namespace). Before the ruleset is loaded the whole
matrix must be open and forwarding ("cannot run", exit 2, otherwise; also without `nft`, `nc` or user
namespaces). The wanted matrix: `br-lan` everything open; `wlan0` TCP 22 open from the four private and
link-local IPv4 kinds and from unique local and link-local IPv6, closed from the documentation addresses, 8080
closed; `eth0.2` and `mob0` both ports closed from every source; ping answered on all four; none of the 24
forward probes answered.

Build step `router:fw-netns` (needs no rootfs): the golden file gives the wanted matrix; the same file
without the jump into zone `mob` must be seen to differ (TCP 22 open on `mob0`).

### Where each check ran

All on the PC (x86-64, WSL2 kernel 6.18, nft 1.0.9), 2026-11-21, one heavy job at a time with `nice -n 10`,
beside other agents' work (load average 3.5 to 9); MIPS code of the 22.03.7 ath79 root file system through the
PC's qemu-mips binfmt entry, in a chroot inside a user namespace. Nothing ran on a router. `tools/gate.sh` was
not run (the orchestrator runs it). No trial build of an image in this part: the image for RT-1043f is built
after u2 and u3, and the recipe checks the size rule then (`91-nmb-uplink` is 15,281 bytes before
compression, `90-nmb-identity` went from 11,136 to 9,979).

| Check | Lines | Result |
| :--- | :--- | :--- |
| `hotplug-selftest.sh --rootfs` | 159 PASS: 45 data stick (unchanged), 31 first-boot cases and 13 first-boot plants (the same cases and plants as before), 36 uplink lines (31 cases in the rootfs copy, 5 checks on the PC), 34 uplink plant lines (33 planted scripts and the text plant) | twice, both exit 0 with the same 159 lines: 42 min 24 s (load average about 4; `repair-fast-no-wait` passed), and 88 min 35 s (load average 8 to 9, other agents' builds; passed again). Standard error: 39 times the shell's "Killed" (the kill walks: 27 of the first-boot part as before, 12 of the uplink part) and the two lines of the data stick part that were there before. The first run also showed `cp: cannot create regular file .../test/firewall.orig: Permission denied`: the uplink part copied a file the first-boot part had left read-only in the copy (the same content, so the run was valid); the setup now overwrites it and every setup step ends the part when it fails, and the second run is that state |
| `build.sh --no-test` (no rootfs) | all 11 steps that run without a rootfs: ok; `router:recipe` (`imagebuilder-selftest.sh`, 120 PASS, unchanged) 368 s; `router:fw-netns` 17 s, `plant caught: without the jump into zone mob TCP 22 is open on mob0` | exit 0, 7 min 30 s |
| `shellcheck -x --severity=style tools/router/*.sh` | | no finding |
| `tools/scan.sh tree` | 933 inputs | 2 hits, both in `WORK_STATUS.md` (lines 336 and 338, not a file of this part); none in a file of this part. The step ends with 1 because of those two |

A first boot of both scripts makes 28 uci calls (17 by 90, 11 by 91); with the three markers set, 2. The
uplink part took about 19 of the 42 minutes of the first run (every tool the cases start is a MIPS
program under emulation: one uci call is about 90 ms, `/etc/init.d/wpad disable` one second); `fw-netns.sh`
takes 6 s per ruleset and ran 20 times in it (the print of the script, 9 files of the walks, 10 planted scripts).

### What the tests cannot show

- **The PC's nft and kernel, not the image's.** nft 1.0.9 on a 6.18 kernel loads what fw4 printed for nft
  1.0.2 on 5.10. The optional guest step of brief 6.5 (`system:uplink-fw`) was **not written**: it is not in
  this part's order, it needs the runner of RT-1043b3, and whether the malta guest has `veth` or `dummy` is
  not known (UNC-10).
- **fw4 with netifd.** Every print here is made with no ubus, which is the state at the firewall's first
  load (START=19, before `network`). After netifd's first reload each zone gets its devices a second time
  from its `network` list; fw4's `set()` drops doubles (read in `fw4.uc` 1621-1630), not seen running.
- A closed probe is "refused, reset, no answer in 2 s, or no answer to the neighbour question": the PC's
  kernel sends no reset to a link-local peer from the input hook, so the test does not tell REJECT from DROP.
- `uci` writes a file by making a new one and renaming it; a power cut inside one commit is not walked (as
  for 90). The walks fail, silence, halve and cut whole uci calls and batches at line ends, and kill the
  script before a call; a kill inside `wpad disable` (between its two links) is not walked.
- That `logger` at boot time reaches `logread` (the script runs from `S10boot`, the log service starts at
  `S12log`): as for 90, the `/dev/kmsg` branch has no case.

### Only a device can show (RT-1043f takes brief 6.6 whole; nothing of it is claimed here)

D-1 (`lan`, `lan6` and `lanfix` together on the bridge; ssh on the leased address, on 192.168.243.1 and on
the link-local address), D-3 (the WAN port gets a lease, ssh there is refused, the route metrics), D-4 and D-7
for the zones `wwan` and `mob` with real devices, D-9 (resolver order, NTP). In addition, from this part:
whether `wpad` is still started in the very first boot (`S10boot` runs the script that removes `S19wpad`
while the start scripts of that boot are already being run; how procd takes a link that went away in between
was not read in its source); how long 91 takes on the 400 MHz CPU (11 uci calls, one awk per batch, `wpad
disable`).

### Open points

1. **After a settings-keeping sysupgrade the supplicant service is on again.** `/etc/rc.d` is not among the
   kept files (`lib/upgrade/keep.d/*`, read in the rootfs), so the new image's `S19wpad` link is back, while
   91 ends at its marker. Harmless for the cable and for ssh; it costs the supplicant's memory on a unit
   without Wi-Fi credentials, and it is the other way round for a unit with credentials only by luck. It
   belongs to u2 (`nmb-wifi` owns the switch; the Wi-Fi hook runs at every boot) or to the recipe
   (the ImageBuilder's `DISABLED_SERVICES`); D-12 should look at it. Not solved here.
2. **Between u1 and u3 the tethering hook is the old one.** `50-nmb-mob` still writes the kernel's device
   name into `network.mob.device`, commits and reloads the network; then `mob6` and the `device` of zone `mob`
   name `mob0`, which does not exist, and the tethering device is in zone `mob` only through the zone's
   `network` list (finding F-2 again until the reload). The image for RT-1043f is built only after u3.
   Likewise `ifname 'wlan0'` of the Wi-Fi hook is u2's; until then the station gets that name because it is
   the first interface of the first radio.
3. The files of `image-files/` are copied as a whole by the recipe; its self-test has no case that asks for
   `91-nmb-uplink` in the staged root by name (the allow list of the staged root is u3's, U-R31).
4. `nmb_end` of 91 does not say what `lan` is (90's line does): 91 never changes an address.
5. An owner's `lanfix` that was lost and is made again by 90 (identity marker deleted by hand) comes back
   without metric 900, because 91 is done by then.
6. The line walks check the state after each line with the configuration read through `uci show` of the
   waiting changes, not after a commit of each prefix; the cut boots (samples) do commit.
7. `hotplug-selftest.sh` is longer by the uplink part: 42 minutes on the PC at a load of 4 (it was 25 to 30),
   88 minutes at a load of 8 to 9.

### Proposed text for other briefs (not edited here)

`docs/briefs/RT-1043a3.md` 9.6, "How the uplink appears", second point, to read:

> - To netifd: `/etc/uci-defaults/91-nmb-uplink` (brief RT-1043u 4.2) adds the interfaces `mob` (`proto
>   dhcp`) and `mob6` (`proto dhcpv6`, no prefix asked) on the fixed device name `mob0`, route metric 40
>   (wired 10 and 20, Wi-Fi 30), so the tethering link carries the unit's own traffic only when no other
>   uplink is up. In fw4 it is in a zone of its own, `mob` (section `firewall.nmb_mob`: `input REJECT`,
>   `forward REJECT`, `device 'mob0'` besides `network 'mob' 'mob6'`), which lets in DHCP and DHCPv6 answers,
>   ping and the ICMPv6 of neighbour discovery, and no ssh. The hook that gives the device the name `mob0` is
>   RT-1043u3's.

`docs/briefs/RT-1043b.md` section 8, point 5, to read:

> 5. **ssh over the uplink.** `wwan` (the Wi-Fi station) is in a firewall zone of its own, `wwan`, which lets
>    key-only ssh (TCP 22) in from private and link-local source addresses only (10.0.0.0/8, 172.16.0.0/12,
>    192.168.0.0/16, 169.254.0.0/16, fe80::/10, fc00::/7; owner decision 2026-11-20, brief RT-1043u 4.5 and
>    Q-U2). `mob` (USB tethering) is in the zone `mob` and the WAN port in `wan`: both refuse ssh. The LAN
>    ports (zone `lan`) let the owner in as before. Q-B1 is answered by that decision.

## Part RT-1043u3: tethering hook and boot guard

Written 2026-11-21 on branch `pkg/RT-1043u3` from `pkg/RT-1043u1` (`4e71e99`). Requirements U-R26 to U-R32
and U-R34 (U-R35, U-R36 for this part). **Nothing was flashed, no router was touched, nothing ran on a
device, no QEMU guest was started.** The Wi-Fi hook, `nmb-wifi` and the `wpad` switch were not touched
(RT-1043u2, written beside this part).

### Files

| File | What |
| :--- | :--- |
| `tools/router/image-files/etc/hotplug.d/net/50-nmb-mob` | rewritten (4.4): driver `rndis_host`, `cdc_ether` or `cdc_ncm`, `ACTION=add`, a name of `[A-Za-z0-9_.-]` up to 15 bytes: renamed to `mob0` when no `mob0` exists; failure: one fixed `logger` line (tag `nmb-mob`). No `uci`, no commit, no reload, no `ifup` (F-2, F-3). The a3-3 hook is gone |
| `tools/router/image-files/etc/init.d/nmb-guard` | new: `START=11`, runs the guard once, returns 0 |
| `tools/router/image-files/usr/libexec/nmb-ssh-guard` | new (4.7, F-4): the five checks and repairs; one log line (tag `nmb-guard`) and one word in `/var/run/nmb-guard/repaired` per repair; nothing written when all hold; ends with 0 always |
| `tools/router/mob-cases.sh`, `guard-cases.sh` | the cases (6.4), inside a rootfs copy under the image's busybox and uci |
| `tools/router/guard-selftest.sh` | runs both, the `rc.d` link, the boot text test and the plants; called at the end of `hotplug-selftest.sh`, also runs alone |
| `tools/router/mob-a33.plant` | the a3-3 hook, kept as a plant only |
| `tools/router/imagebuilder.sh` | `stage_files`: guard and init script 0755, the hook 0644 |
| `tools/router/imagebuilder-selftest.sh`, `imagebuilder-cases.sh`, `staged-root.want` | U-R31: the staged root holds exactly the allow list (by path and type) and the four modes; plant `preinit-file` |

`banner.failsafe` and the comment of 90 already said what the ways back are (F-6, done before this part);
the recipe's identity case checks that text (U-R34) and was not changed.

### Choices where the brief leaves room

- **Zone repair.** `lanfix` goes into zone `lan` only when that zone has `input ACCEPT`; otherwise (or with no
  zone `lan`) a zone `nmb_fix` (`name nmbfix`, input and output ACCEPT, forward REJECT, network `lanfix`,
  the LAN device) is written, input before name. A zone is read whether it is named (`firewall.nmb_mob`) or
  not, and with list or old space-separated values.
- **dropbear check.** `Port` must be `'22'` as written (an unset port counts as wrong and the file is replaced:
  the image's file sets it). "Off" is `off`, `0`, `no` or `false`. One good section is enough; the owner's
  other sections stay.
- **Key.** Only the first line of `/rom/etc/dropbear/authorized_keys` is the image's line. A link in place of
  the key file is made a file of its own with what the link showed (the target is not written). A last line
  without its newline gets one before the image's line.
- **No lan device or one that is not a name:** the `lanfix` and zone checks are left out (the guard never
  writes `network.lan`). An unreadable `network` file: the same.
- `lanfix` made again by the guard gets no `metric 900` (as in u1's open point 5): the brief's repair list
  does not name it; `lanfix` has no gateway, so no default route depends on it.
- Boot text test: `sleep` is allowed in the data-stick hook `hotplug.d/block/50-nmb-data` as well as its
  worker (the hook's stop path waits `sleep 1`, written by a3-3); `usr/libexec` and `usr/sbin` are checked
  for everything but `sleep` (they are not run from hotplug or init besides the guard and the worker).

### Tests (requirement -> case)

| Id | Cases |
| :--- | :--- |
| U-R26 | `renamed-rndis_host`, `renamed-cdc_ether`, `renamed-cdc_ncm`, `renamed-long-kernel-name`, `other-driver-untouched`, `usb-ethernet-untouched`, `no-driver-link-untouched`, `rename-fails-one-log-line`, `odd-names-refused`, `empty-name-refused`, `remove-does-nothing`, `move-does-nothing`, `add-twice-one-rename`, `mob0-itself-no-call`; every case fails on any recorded `uci`, `ubus`, `ifup`, `ifdown` or `/etc/init.d/network` call. Plants `mob.a33` (the a3-3 hook) and `mob.nodriver` |
| U-R27 | `second-device-stays-unconfigured` |
| U-R28 | 41 guard cases (`all-good-writes-nothing`: checksum, mode, owner, time of every file, no word, no log line; `lanfix-*`, zone, `dropbear-*`, `key-*`, `wireless-*`, `network-unreadable-repairs-nothing`, `no-lan-device-*`, `no-rom-ends-with-0`, `all-at-once`); after each repair a second run must change nothing. Plants: each of the five checks removed, a key repair that overwrites the owner's lines, an exit 1 |
| U-R29 | `boot-text`; plants `reboot-in-init-script`, `sleep-in-hook` |
| U-R30 | `guard-rc-link` (the image's `rc.common enable` in the copy makes `S11nmb-guard`, sorted before `S19firewall`, `S19dropbear`, `S20network`); `boot-text` START rule, plant `guard-start-50` |
| U-R31 | recipe case `staged-root`, plant `preinit-file` |
| U-R32 | the mistakes table of 4.7: hook bug -> device stays unnamed (`rename-fails-one-log-line`); lanfix, dropbear file, key removed -> `lanfix-missing-*`, `dropbear-file-missing`, `key-file-missing`; the rest is D-lines below |
| U-R34 | recipe case `identity` (`failsafe-text`, `tftp-named-in-the-image`), unchanged |
| U-R35 | the key fixtures are made-up bodies; no name, passphrase or country in any file of this part |

### Where each check ran

RESULTS_PLACEHOLDER

### Only a device can show (nothing of it is claimed here)

D-7 (a phone becomes `mob0`, gets a lease, port 22 closed from the first second, also when plugged in before
power-on; no switch line, no loss of the cable session), D-11 (guard repairs a deleted `lanfix`, `logread`
names it, no flash write on a clean boot), D-2 (failsafe). Also not known off the device (UNC-2): the event
order at boot, that the device is down at `add`, that netifd takes up a renamed device. Whether the guard's
`logger` at S11 reaches `logread` (the log service starts at S12): the `/dev/kmsg` branch has no case, as for 90.

### Open points

1. **Merge with u2.** u2 adds `usr/sbin/nmb-wifi` (0755): `staged-root.want` and the mode line of
   `staged_root_bad` must name it, and `stage_files` must set its mode; the boot text test checks
   `usr/sbin` for `reboot`, `/etc/init.d/network`, `wget`, `nc`, `ping` (not `sleep`). Whoever merges second
   adds the line.
2. A `lanfix` that sits in an owner zone with `input REJECT` stays there besides `nmb_fix`; fw4 jumps by
   device in zone order, so the REJECT zone may still win for the LAN device. The guard does not take a
   network out of an owner's zone (the brief forbids changing the owner's sections); not walked in fw4.
3. A second phone (`mob0` there) keeps its kernel name; when the first is pulled, the second is not renamed
   until it is plugged again (no event).
4. Old `option network 'lan lanfix'` in a zone that the guard must add to: uci `add_list` on a plain option
   is not walked.

### Proposed for shared files (not edited here)

- `CHANGELOG.md`: "Router image: USB tethering gets the fixed name mob0 without any configuration write or
  network reload; a boot guard (nmb-guard, before the firewall, dropbear and the network) restores lanfix,
  its firewall zone, the dropbear settings and the image's ssh key when they are missing or changed."
- `tools/router/build.sh` text of `router:hotplug`: add "the tethering hook, the boot guard and the boot
  text (guard-selftest.sh)". The step itself needs no change (hotplug-selftest calls it).
