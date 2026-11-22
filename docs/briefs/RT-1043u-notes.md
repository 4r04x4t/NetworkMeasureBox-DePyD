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

## Part RT-1043u2: Wi-Fi credentials

Written 2026-11-21 on branch `pkg/RT-1043u2` from `pkg/RT-1043u1` (`4e71e99`). Requirements U-R16 to U-R25,
and the u1 open point 1 (the supplicant service after a settings-keeping sysupgrade), which the orchestrator
gave to u2. A first run of this part was cut off; its uncommitted work (the script, the hook change, the
cases and the fakes) was reviewed against brief 4.3, 4.6, 6.3 and 6.4, kept, and finished here (commit
`3b2c059` holds it as it was found). **Nothing was flashed, no router was touched, nothing ran on a device or
in a QEMU system guest.**

### Files

| File | What |
| :--- | :--- |
| `tools/router/image-files/usr/sbin/nmb-wifi` | new: brief 4.6 (busybox ash, 0755) |
| `tools/router/image-files/etc/hotplug.d/ieee80211/20-nmb-wifi-sta` | changed: mode 0600 root at every `add` event; `ifname 'wlan0'`; the switch of the supplicant service follows the settings at every `add` event (below) |
| `docs/cli/nmb-wifi.md` | new: the command reference (roadmap 6B.7), the usage block compared byte for byte |
| `tools/router/wifi-cases.sh`, `tools/router/wifi-hook.sh` | the cases of 6.3 and 6.4 (hook), run in the rootfs copy |
| `tools/router/wifi-fakes.sh` | the recorders and stubs (every busybox applet, uci, wifi, wpad, iw, ubus, logger, sleep, id, the forbidden programs) |
| `tools/router/wifi-selftest.sh` | the runner: its own rootfs copy, a clean environment (`env -i`), the cases, the doc check, 24 planted copies |
| `tools/router/hotplug-selftest.sh` | runs `wifi-selftest.sh` at its end |

### Where the brief and the code differ, and what was chosen

1. **The supplicant switch after a sysupgrade (u1 open point 1).** Brief 4.3 has only 91 and `nmb-wifi`
   switch `wpad`. The hook now does it too, at every `add` event of the radio (every boot): the service is
   wanted exactly when radio and station are both not disabled and `ssid` and `key` exist (only uci's status
   is asked; the values are never read into the hook). Without it and with an `S??wpad` link: `wpad
   disable`, `wpad stop`; wanted and without the link: `wpad enable`, `wpad start`; when both agree nothing is
   called. Cases `hook-upgrade-*`, plant `hook-no-wpad-switch`. A unit without a radio has no `ieee80211`
   event, so there the switch stays as the image brings it after a sysupgrade (on; 91 switched it off at the
   first boot only): open point u2-1 below.
2. **Lock file** is `/var/run/nmb-wifi.lock`, not `/var/lock/...` (both in RAM on OpenWrt; `/var/run` is the
   folder the image's other NMB scripts use). It must be a plain file, not a link (case
   `lock-file-not-followed`).
3. **`off` and `clear` remove the supplicant's working file** `/var/run/wpa_supplicant-wlan0.conf` (KL-1
   gets smaller: the secret lies in RAM only while the radio is on). Not in the brief; no other file is
   touched.
4. **The radio is not switched on while the file holds another Wi-Fi interface section** (an owner's access
   point added by hand): `set` and `on` refuse (`other-interface-refused`). The station section is written
   whole at every `set` and `on` (`station-written-whole`), `mode 'sta'` always.
5. `nmb-wifi set` uses `sleep 1` in its bounded wait (40 steps). It is not a boot or hotplug script; the boot
   text test of u3 (U-R29) must exempt `usr/sbin/nmb-wifi` from its `sleep` rule, or limit that rule to
   hooks and init scripts as brief 6.4 words it.

### Tests

`tools/router/wifi-selftest.sh --rootfs ~/nmb-work/RT-1043a/rootfs`: a copy of the 22.03.7 ath79 rootfs,
chroot in a user namespace, MIPS programs through the PC's qemu-mips binfmt entry (qemu-user); the image's
ash, uci, flock, wc, tr, jsonfilter and hotplug-call are real, all else recorded or stubbed. Values are made
up (`example-net`, `needle-net-7Qx`, ...).

| Requirement | Cases | Plants that must fail them |
| :--- | :--- | :--- |
| U-R16 | `hook-first-boot`, `hook-second-event`, `hook-other-actions`, `hook-link-not-followed`, `image-has-no-secrets` | `hook-no-chmod`, `hook-no-ifname`, `hook-ssid` |
| U-R17 | `set-stores` (order commit, enable, start, `wifi up`), `off-keeps`, `clear-removes`, `hook-first-boot`, `hook-upgrade-without-credentials`, `hook-upgrade-with-credentials`, `hook-upgrade-radio-off` | `order-swapped`, `hook-no-wpad-switch` |
| U-R18 | all command cases; `help` (usage on `--help`, `-h`, after a usage error; the installed file is the one tested); `help-equals-doc` (PC) | |
| U-R19 | `needle` (argv, environment of every child, stub stdin, output, log, every file changed since the start but `wireless`), `refuse-xtrace` (twice), `round-trip` (95 printable characters, quotes, `$`, backslash, UTF-8, 0xFF) | `quote-removed`, `key-by-uci-set`, `name-echoed`, `name-logged`, `no-xtrace-refusal` |
| U-R20 | `refuse-*` (25 runs) | `no-length-check`, `no-ascii-check`, `no-hex-check`, `no-name-length`, `no-name-control`, `no-third-line-check` |
| U-R21, U-R03 | `cable-side-untouched` (SHA-256 of `network`, `firewall`, `dropbear`, `system`; no forbidden call; no program outside a fixed list), `mode-before-write`, `refused-wireless-link`, `refused-wireless-owner`, `half-way-*`, `waiting-changes-dropped`, `apply-failure-said`, `second-run-refused`, `lock-file-not-followed` | `reload-config`, `chmod-after-write`, `link-followed`, `no-lock` |
| U-R22 | `set-connects-later`, `set-never-connects` (limit reached, credentials kept, exit 0), `set-wrong-passphrase` (associated, not authorized) | `wait-without-limit` |
| U-R23 | `on-refused-without-credentials`, `off-keeps`, `on-again`, `clear-removes`, `no-station-section` | `clear-keeps-key` |
| U-R24 | `status-fixed-words` (grammar, IPv6 only, not authorized, iw text with needles and odd numbers) | `status-passes-iw` |
| U-R25 | `refuse-country-form` (6), `refuse-no-country` (3), `image-has-no-secrets` | `no-country-check` |

Fixes to the cases the cut-off run left, found by running them: the stubs printed an error for every stub
file that was not there; the case environment carried the PC's whole environment into the chroot (now `env
-i`; the needle case allows `PATH`, `PWD` and the shell's `SHLVL` only); `called` matched any part of a line
(`logger -t nmb-wifi radio off` counted as a call of `wifi`); the half-way cases compared the file byte for
byte, but uci moves an option it sets again to the end of its section, so they now compare the options with
their sections, sorted; `status-fixed-words` counted the lock file of the `set` before it as a write;
`cable-side-untouched` wanted exactly one list of programs, now no program outside a list.

### The orchestrator's ruling on the supplicant after `sysupgrade -c` (U-R17)

Found by the u1 check: the new squashfs brings `S19wpad` and `K21wpad` back, and 91 ends at its marker before
its `wpad` step, so the supplicant ran at every boot with no credentials. Two fixes, neither gated by the
marker:

1. The Wi-Fi hook, at every `add` event of the radio (every boot): the switch follows the settings, both
   ways (above, point 1). Cases `hook-upgrade-without-credentials` (kept `/etc/config` and fresh links: the
   links are removed and the service stopped), `hook-upgrade-with-credentials`, `hook-upgrade-radio-off`;
   plant `hook-no-wpad-switch`.
2. `91-nmb-uplink` (a u1 file, changed here on the ruling): with the marker set it now calls
   `nmb_wpad_follow` before it ends: one `uci -q show wireless`; unless the station and its radio are
   `disabled '0'` and `ssid` and `key` exist, `wpad disable` when a start or stop link is there. It writes
   no configuration. This also covers a unit with no radio (no `ieee80211` event). u1 case
   `runs-once-marker` changed: the sysupgrade boot now has both links back and must end with the service
   off and 3 uci calls (was 2); new case `runs-once-marker-credentials-kept`: with the station on and a
   name and key kept, the links stay.

### Open points (u2)

1. (u2-1) With credentials kept but the service off (an image older than this one), only the hook switches
   it on; 91 switches off only. A unit with a radio always gets the hook's event, so this is closed in
   practice; not seen on a device (D-12).
2. `docs/cli/README.md` (the command index) should get the line `| nmb-wifi (router image) |
   [nmb-wifi.md](nmb-wifi.md) | case help-equals-doc of tools/router/wifi-selftest.sh |`: proposed, not
   edited (orchestrator's file).
3. CHANGELOG entry proposed: "Router image: `nmb-wifi` sets the Wi-Fi uplink's name, passphrase and country
   over ssh from standard input; the router is a WPA2 station only; the supplicant service runs only while
   the station is on with credentials, also after a settings-keeping sysupgrade. Not tested on a device."
4. The boot text test of u3 must exempt `usr/sbin/nmb-wifi` from its `sleep` rule (above, point 5).
5. KL-1 stays (the supplicant's working file in RAM while the radio is on).
6. Only a device shows (RT-1043f, brief 6.6): D-4, D-5, D-6, D-10, D-12 for this part; none run.

### The orchestrator's minor item from the u1 check: `render_rules` and port ranges

`render_rules` (tools/router/uplink-selftest.sh) matched only a literal 22 after `dport`; a range (`dport
20-30`) or a set with a range (`{ 1-100, 443 }`) holding 22 passed unseen. It now parses the dport item list
(`has22`: single ports, sets, ranges). Plant `plant-ssh-port-range` (run in `uplink_real`, needs no rootfs):
the golden print with `tcp dport 20-30 accept`, `{ 1-100, 443 }` and `{ 80, 21-23 }` in chain `input_mob`
must each give "TCP 22 is named in chain input_mob"; the golden itself still breaks no rule, and `23-30` is
not counted as 22.

### Where each check of u2 ran

All on the PC (x86-64, WSL2 kernel 6.18), 2026-11-21, `nice -n 10`; MIPS programs of the 22.03.7 ath79
rootfs (`~/nmb-work/RT-1043a/rootfs`) through the PC's qemu-mips binfmt entry, chroot in a user namespace.
No QEMU system guest (6.5 not run; `qemu.lock` not taken), no router.

| Check | Result |
| :--- | :--- |
| `tools/router/hotplug-selftest.sh --rootfs ~/nmb-work/RT-1043a/rootfs` (now with the Wi-Fi part at its end) | **exit 0**, 254 PASS lines, no FAIL, 68 min 16 s; ends `wifi-selftest: all cases passed` and `hotplug-selftest: all cases passed`. Includes `runs-once-marker`, `runs-once-marker-credentials-kept`, `plant-ssh-port-range`, `plant-guard-removed` (both marker cases). Standard error: the 39 "Killed" of the kill walks and the two data-stick lines, as before |
| the Wi-Fi part in it (`wifi-selftest.sh`) | 89 case lines (63 of nmb-wifi, 8 of the hook, `help-equals-doc`), 24 plants each failing exactly its cases; about 25 min |
| `shellcheck -x --severity=style tools/router/*.sh` and the new image files | no finding |
| `render_rules` on the golden and the three range plants, alone on the PC | golden: no rule broken; each plant named |

Not run: `tools/gate.sh`, `build.sh`, `imagebuilder-selftest.sh` (the staged-root allow list is u3's), an
image build, the guest step, anything on a device.

### Round after the independent check (10 minors, 2026-11-21)

| Item | Fix | Fails before the fix |
| :--- | :--- | :--- |
| m1 | `nmb-wifi` refuses allexport (`sh -a`, `SHELLOPTS=allexport`) like xtrace, and before it starts any program removes every exported variable but `PATH` (read from the shell's own `export -p`, no program sees the old environment) | cases `needle-exported` (13 of the script's variable names come in exported), `refuse-allexport` (2); plants `environment-kept`, `allexport-not-refused` |
| m2 | standard input (not a terminal) is read whole, at most 128 bytes, with every NUL turned into 0x01, which the checks of both values refuse | `refuse-nul` (3: in the name, in the key, first byte), `refuse-too-long`; plants `nul-dropped`, `no-input-limit` |
| m3 | from the batch on, INT, TERM and HUP end with one fixed line: before the commit the waiting change is dropped ("interrupted: nothing was changed"), after it "interrupted: the new settings are stored but not all applied; the same command again, or a reboot, applies them"; the trap ends when the change is applied. Header comment says so | `interrupted-before-commit` (uci stub sends TERM during the batch), `interrupted-after-commit` (wifi stub sends TERM during `wifi up` and `wifi down`); plant `no-trap` |
| m4, m9 | one rule file `/usr/libexec/nmb-wifi-state` (new, sourced, 0644 from git), used by the hook, by 91 at its first run and at later runs, and by `status`: wanted when the station names by a plain name a `wifi-device` section, neither has `disabled '1'` (netifd's rule: a missing option is on), and the station has a name and a key. 91 without the file switches the service off | hook: `hook-follow-rule` (9 states, both directions); 91: `runs-once-marker-follows-the-rule` (5 states), `wpad-follows-kept-credentials` (first run over kept credentials); plants `lib-*` (6), `wpad-rule-not-asked` |
| m5 | the checker's hook plants now fail: station or radio flag ignored, name or key not asked (`hook-follow-rule`), radio not switched off by the first event (`hook-radio-made-off`, the detect stub writes the radio switched on); nmb-wifi without the trap (`no-trap`); 91 fixtures with credentials and the station off, the radio off | as named |
| m6 | `off` and `clear` take a station that names no plain radio, or one that is not there, as "no radio": the station is switched off, name and key deleted, no radio section touched, no `wifi down` | `off-clear-odd-device` (4 values); plant `odd-device-refused` |
| m7 | the hook deletes, at every add event, every Wi-Fi interface section but `nmb_uplink` that is not `mode 'sta'` (named or anonymous); the first-time batch is built in the same pass | `hook-later-radio-no-ap`; plant `hook-ap-kept` |
| m8 | `render_rules` counts an accept of an uplink chain that may let TCP 22 in though it names no 22: a port with `!=`, `<`, `>`, a named set, or no port, unless the rule is UDP or ICMP | `plant-ssh-port-range`: 11 kinds of line |
| m10 | the rule file reads `uci show /etc/config/wireless` (the path form applies no waiting changes, seen with the image's uci: `-t` does not keep `/tmp/.uci` out); `status` and the hook use it | `status-reads-flash`, `hook-reads-flash`; plants `status-reads-waiting`, `lib-reads-waiting` |
| text | "the file holds another Wi-Fi interface section; nothing was changed" (was "the radio stays off") | |

Known limits left: the hook's own writes (first time, access points) still commit through `/tmp/.uci`, so a
change someone left waiting in `wireless` at boot time would be committed with them (nothing waits at boot;
`nmb-wifi` drops waiting changes before it writes). A NUL typed at the prompts on a terminal is dropped by
the shell's `read -s` (the check is for standard input that is not a terminal). The recipe's staged-root
allow list (u3) and its mode list must name `usr/libexec/nmb-wifi-state` (0644) and `usr/sbin/nmb-wifi`
(0755): proposed for u3, not edited here.

Runs of this round (PC, qemu-mips binfmt, chroot in a user namespace, the 22.03.7 rootfs; load average 8 to 10
from other agents): `wifi-selftest.sh --rootfs ...` exit 0 (123 PASS, of them 39 plants; 51 min). The final
`hotplug-selftest.sh --rootfs ...` exit 0: 287 PASS, no FAIL line, 104 plant lines, 74 min; it ends `wifi-
selftest: all cases passed` and `hotplug-selftest: all cases passed`. Standard error has 40 "Killed" (one more
kill walk step: the read of wireless 91 makes now) and the two known data-stick lines. `shellcheck -x
--severity=style` on `tools/router/*.sh` and the four image files: no finding. Found and fixed on the way:
four 91 fixtures were not valid files (`printf %s` of `\t`), the plant expectations of `guard-removed` and
`wpad-rule-not-asked`, and `leaks` ending the case script under pipefail when no other file had changed.
Not run: the guest, a device, `gate.sh`, `build.sh`, the recipe self-test.

### Round 2 after the check (F1 to F5)

| Item | Fix | Fails before the fix |
| :--- | :--- | :--- |
| F1 | `render_rules`: whether a line may match TCP is decided from the protocol it matches (`tcp`, or `l4proto`/`ip protocol`/`ip6 nexthdr` whose value is tcp or 6, a set holding it, or a negation; no protocol named counts as any) | `plant-ssh-port-range`, now in input_mob, input_wwan and input_wan, with `meta l4proto { tcp, udp }`, `meta l4proto != udp`, `ip protocol { tcp, udp } th dport != 53`, `meta l4proto 6` added (15 kinds) |
| F2 | (case only) | `needle-exported` also passes `FOO=x-foo-ZQZ`, which must be in no recorded environment |
| F3 | `interrupted` decides by `put_phase`, set as each step returns (`batch`, `commit`, `stored`); only a signal that came while `uci commit` ran is told by the waiting changes | `interrupted-before-commit` and `interrupted-after-commit` each with TERM, INT and HUP; new `interrupted-during-commit` (the uci stub sends the signal during the commit, which is then done: the "stored" line). Plant `no-trap` fails all three |
| F4 | netifd reads `disabled` through libuci's `uci_to_blob`. Its bool rule (`blob.c`, `uci_attr_to_blob`, github.com/openwrt/uci master, read 2026-11-22; the 22.03.7 rootfs's `libuci.so` holds the strings `true` and `false` and no `yes`/`on`): `1` and `true` are true, `0` and `false` false, any other word is dropped, so the option counts as missing (on). `nmb-wifi-state` now takes `'1'` and `'true'` as off. (The shell's `get_bool` of `/lib/functions.sh` also takes `on`/`yes`/`enabled`, but netifd does not use it for this option.) | `hook-follow-rule` fixtures `station-true`, `radio-true` (off), `station-yes`, `radio-on-word` (on); plants `lib-true-not-off`, `lib-yes-is-off` |
| F5 | (cases only) | `status-reads-flash`: a section `nmb_uplink` of type `wifi-device` gives `radio: off` (plant `lib-type-not-checked`; the hook cannot show it, it writes a new station then); uplink case `runs-once-marker-rule-file-missing`: 91 without `/usr/libexec/nmb-wifi-state` switches wpad off over kept credentials (plant `wpad-open-without-rules`) |

Runs of round 2: `hotplug-selftest.sh --rootfs ...` (at 1d5fc9b) exit 1 only because the plant `lib-yes-is-off`
was a broken sed (`\&`): its uplink part passed whole (`runs-once-marker-rule-file-missing`,
`plant-wpad-open-without-rules`, `plant-ssh-port-range` with 15 kinds in three chains), and every Wi-Fi case
and every other plant passed (292 PASS lines). After the sed fix (38a347d), `wifi-selftest.sh --rootfs ...`
alone: exit 0, 127 PASS (42 plants). `shellcheck -x --severity=style`: no finding. The uplink part cannot
run without the hotplug runner (it uses the copy that the first-boot part prepares), so it was not run again
after 38a347d; nothing it runs changed in that commit.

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

All on the PC (WSL2, 6.18 kernel), user namespace + chroot into a copy of the 22.03.7 rootfs, its MIPS
busybox and uci through binfmt qemu-mips. No QEMU system guest, no device.

| Command | Result |
| :--- | :--- |
| `tools/router/guard-selftest.sh --rootfs <rootfs>` (after the merge of int/2 `99b53fc`) | 15 hook cases, 41 guard cases, `guard-rc-link`, `boot-text`, 3 text plants, 9 case plants: 70 PASS, exit 0, 623 s |
| `tools/router/hotplug-selftest.sh --rootfs <rootfs>` (merged tree) | data stick, first boot and uplink parts: 247 PASS; the Wi-Fi part failed in its three HUP cases, exit 1 after 3755 s. Cause: the run was started under `nohup`, which leaves SIGHUP ignored for every child, so the cases that send HUP saw nothing. The guard part did not run in that run (it comes after Wi-Fi) |
| `tools/router/wifi-selftest.sh --rootfs <rootfs>` again, without `nohup` | 127 PASS, exit 0, 2716 s |
| `tools/router/imagebuilder-selftest.sh <ipktool>` (merged tree, with the identity fix) | 125 PASS, exit 0, 416 s; `staged-root` and `plant-preinit-file-caught` among them |
| `shellcheck -x --severity=style` (bash scripts), `shellcheck -s sh` (image scripts, case files) | no finding |

**One whole `hotplug-selftest.sh` run with exit 0 on the merged tree did not happen**: its parts passed in two
runs as above. The plants show each check fails without the code it protects (13 here, plus `preinit-file`).

### Only a device can show (nothing of it is claimed here)

D-7 (a phone becomes `mob0`, gets a lease, port 22 closed from the first second, also when plugged in before
power-on; no switch line, no loss of the cable session), D-11 (guard repairs a deleted `lanfix`, `logread`
names it, no flash write on a clean boot), D-2 (failsafe). Also not known off the device (UNC-2): the event
order at boot, that the device is down at `add`, that netifd takes up a renamed device. Whether the guard's
`logger` at S11 reaches `logread` (the log service starts at S12): the `/dev/kmsg` branch has no case, as for 90.

### Open points

1. **Merged with u2** (int/2 `99b53fc`, merge `1c3b1f3`): the allow list and the mode check name
   `usr/sbin/nmb-wifi` (0755) and `usr/libexec/nmb-wifi-state` (0644), `stage_files` sets both; the boot text
   test leaves `usr/sbin` and `usr/libexec` out of the `sleep` rule (nmb-wifi's bounded wait) and checks them
   for the rest. The recipe's identity case still asked for the hook's old line `set wireless.$radio.disabled`
   and failed (`wifi-sta`) on int/2 itself; fixed in `cdf589b`.
2. (Round 1; it was blocker B1 of the check, and round 2 removed it: see below.) A `lanfix` in an owner zone
   with `input REJECT` kept ssh closed whatever zone the guard added.
3. A second phone (`mob0` there) keeps its kernel name; when the first is pulled, the second is not renamed
   until it is plugged again (no event).
4. (Round 1; gone with the zone repair in round 2.)

### Proposed for shared files (not edited here)

- `CHANGELOG.md`: "Router image: USB tethering gets the fixed name mob0 without any configuration write or
  network reload; a boot guard (nmb-guard, before the firewall, dropbear and the network) restores lanfix,
  a firewall include that keeps key-only ssh open on the LAN ports whatever the zones say, the dropbear
  settings and the image's ssh key when they are missing or changed."
- `tools/analyse.sh` step `shellcheck`: its list is `*.sh`, so the image's scripts (no suffix) are not in
  it. Proposed: add the files of `tools/router/image-files/{etc/init.d,etc/uci-defaults,etc/hotplug.d,usr/libexec,usr/sbin}`
  with `-s sh`. Until then `guard-selftest.sh` runs that check itself (case `image-shellcheck`).
- `tools/router/build.sh` text of `router:hotplug`: add "the tethering hook, the boot guard and the boot
  text (guard-selftest.sh)". The step itself needs no change (hotplug-selftest calls it).

### Round 2 (2026-11-22): the independent check of 9ace7c9 and the orchestrator's decision

The check failed 9ace7c9 with 1 blocker, 5 majors and 9 minors. What changed, by finding:

- **B1, decided by the orchestrator:** ssh on the cable is no longer proven through zones. The guard keeps
  its own fw4 include `firewall.nmb_lanssh` (type `nftables`, `position chain-prepend`, `chain input`; 22.03.7's
  fw4 calls the position `chain-prepend`, read in `fw4.uc` 1506-1521 and `templates/ruleset.uc` 98, where it
  is printed after the loopback accept and before `ct state established,related`) and its file
  `/etc/nmb-guard/lan-ssh.nft` (root 0644) with one rule, `iifname "br-lan" tcp dport 22 accept` (and the
  `lanfix` device if it differs). The zone check and the zone `nmbfix` are gone. Brief 4.7 says so. Proof by
  render, not by configuration text: for zone `lan` REJECT, `br-lan` also in a REJECT `wan` zone moved first,
  zone `lan` disabled with `defaults input REJECT`, and `input 'accept'` in lower case, the image's fw4
  prints a ruleset (`utpl -S main.uc`, `ACTION=print`, no ubus); the include line is replaced by the file and
  the ruleset is loaded with the PC's nft in a network namespace (`fw-netns.sh`): TCP 22 open on `br-lan`
  from all 8 kinds of source, closed on `eth0.2`, `wlan0` and `mob0` (24 lines). Plant: a guard that never
  writes the include; zone `lan` REJECT and wan-first then close TCP 22 on `br-lan`. fw4 warns for the
  disabled zone ("is disabled, ignoring section"); that one warning is allowed in that case only.
- **system:fw is not closed by this.** That step (`qemu-system.sh`) wants the `nmbd` package's own include
  (the NMB ports dropped on WAN, brief RT-1043 10) and is run in a guest without this image's files; the
  guard's rule has no word "nmb" in it, so the step's `grep -q nmb` cannot pass by it by accident.
- **M2:** `lanfix` with `auto` off, `disabled` on, an address that is not a quad of 0-255, or a mask that is
  not contiguous fails the check and is repaired (`auto` and `disabled` deleted; an invalid address or mask
  becomes 192.168.243.1/255.255.255.0). An address with a `/prefix` and no mask counts as valid.
- **M3:** every guard case compares, before and after the run, `uci show network` but `lanfix`, `uci show
  firewall` but `nmb_lanssh`, and (when not the repair) the wireless, dropbear and key files by checksum,
  mode, owner, modification and change time. The checker's plants are re-made on the new code:
  `guard.lantouch`, `guard.wandel`, `guard.wanin`, `guard.wtouch`, each failing exactly its cases.
- **M4:** the boot text test no longer leaves out `usr/libexec` and `usr/sbin`. Exact exemptions: `usr/sbin/nmb-wifi`
  (the owner's command; only the reboot and network-restart rules), `usr/libexec/nmb-data-worker` and
  `etc/hotplug.d/block/50-nmb-data` (the data stick; not the sleep rule: the hook's stop path has its own
  `sleep 1`, written by a3-3, so it had to be named too). A command is found at a line start, after `; & | (
  { \` $(`, `then`, `do`, `else`, and after `exec`, `busybox`, `command`, `env`, `xargs`, with or without a path
  or quotes. Forbidden in boot and hotplug files: `reboot`, `poweroff`, `halt`, `reload_config`, the network
  init script (quoted or not), `ubus call network restart|reload`, `wget`, `uclient-fetch`, `curl`, `nc`,
  `ping`, `ping6`, `nslookup`, `ifup`, `ifdown`, `wifi`, `ubus`, `sleep`, `usleep`. All 13 of the checker's
  planted trees (`bt2`-`bt14`) are found and its untouched tree `bt1` is clean; 16 text plants of my own and
  START 10, 19 and 50 are found.
- **M5:** `guard-cases.sh` and `mob-cases.sh` have `set -euo pipefail`, no `eval` (each check is a function),
  no pipe to `tee` (results go to a file, then `cat`). `uplink-selftest.sh`, `wifi-fakes.sh` and
  `wifi-hook.sh` (u2 and u1 files, sourced) carry the strict-mode line too; it repeats what the sourcing
  script has set.
- **Minors:** (1) a uci repair counts only when `uci changes CONFIG` is empty after its commit; a uci wrapper
  that drops every commit shows the guard then logs "could not repair" (`commit-not-written-is-no-repair`,
  plant `guard.nocommitcheck`). (2) `/etc/dropbear` as a link: refused with the log line, nothing written.
  (3) `authorized_keys` as a folder: refused, no stray file. (4) `wireless` as a link: not followed, logged.
  (5) the dropbear repair puts the image's file back and adds the owner's other sections again (named and
  unnamed; plant `guard.dbwhole`). (6) gone with the zone check. (7) every odd name of the hook cases now has
  a device with a tethering driver at the path it names, and a name of 16 bytes is a case of its own (plants
  `mob.noname`, `mob.nolen`). (8) START must be 11 to 18: after `boot` (10, which runs `/etc/uci-defaults`,
  where `lanfix` is made) and before `firewall` and `dropbear` (19); the `rc.d` link is still asked to be
  `S11nmb-guard`. (9) see the proposal above; `guard-selftest.sh` case `image-shellcheck`.
- **int/2 gate at 946dece**, on u1 and u2 files this branch already touched: `wifi-cases.sh` (1025 lines) is
  split into `wifi-cases.sh`, `wifi-cli-cases.sh` and `wifi-state-cases.sh`, and `uplink-cases.sh` (524) gives
  its supplicant and a3-3 upgrade cases to `uplink-wpad-cases.sh`; every case is kept, the selftests copy the
  new files. The MAC-looking literal of `wifi-cases.sh` (the RFC 7042 documentation address) is put together
  at run time; the made-up key lines of `guard-cases.sh` likewise.

#### Where round 2 ran (code of a21c452; PC, user namespace + chroot into the 22.03.7 rootfs copy, MIPS through binfmt; no guest, no device)

| Command | Result |
| :--- | :--- |
| `tools/router/hotplug-selftest.sh --rootfs <rootfs>`, started with `setsid` (not `nohup`) | exit 0 after 5619 s, 432 PASS: data stick, first boot, uplink, Wi-Fi (`wifi-selftest: all cases passed`, on the split case files) and `guard-selftest: all cases passed` |
| within it, `guard-selftest.sh` | 139 PASS: 21 hook cases, 68 guard cases (5 of them render cases), 5 render matrices `ssh-on-the-cable-only-*`, `guard-rc-link`, `boot-text`, `image-shellcheck`, 19 text plants, 21 case plants (4 hook, 17 guard), 2 render plants |
| `tools/router/imagebuilder-selftest.sh <ipktool>` | exit 0 after 259 s, 125 PASS |
| `tools/analyse.sh cleancode scriptrules shellcheck` | all three ok |
| `tools/scan.sh tree` | ok |

A first `guard-selftest.sh` run of the uncommitted code (1781 s) passed every case and render and failed in two
plants whose wanted lists were wrong (a folder in place of the key file is also refused by the later copy
step; the wtouch plant breaks `wireless-0644` too); the lists were corrected before a21c452.

### Round 3 (2026-11-22): the recheck of 18fdff2

B1 confirmed fixed; one major and two minors, and the orchestrator corrected its round-2 decision:

- **Major:** with `lanfix.device` on an uplink device (`eth0.2`) and the network repair's batch failing, the
  rule became `iifname { "br-lan", "eth0.2" } tcp dport 22 accept` and opened the WAN port. Now `nft_text`
  takes the LAN device only (`network.lan.device`), and the guard writes nothing for ssh (logs "could not
  repair ssh") when that device is an uplink's (`wan`, `wan6`, `wwan`, `wwan6`, `mob`, `mob6`) or `wlan0` or
  `mob0`. Cases `ssh-names-br-lan-only:eth0.2`, `:wlan0`, `:mob0` (lanfix forced there, every batch that
  commits network fails; the file names `br-lan` only), `ssh-lan-device-is-an-uplink-refused`; render
  `lanfix-on-wan` (the same state; the matrix asks WAN port 22 closed). Plants `guard.fixdev` (the rule on
  lanfix's device: the three cases fail, and its render opens TCP 22 on `eth0.2`) and `guard.anylandev`.
- **Minor:** an owner's include at `chain-prepend` of `input` written before the guard's came first and
  its drop won; the guard's delete-and-set repair put its section last. Now the guard keeps `nmb_lanssh` the
  first section of the file (`uci reorder firewall.nmb_lanssh=0`, also when only the order is wrong), and
  the check asks that it is the first include of chain `input` at `chain-prepend`. Case
  `ssh-include-moved-first`, render `owner-drop-first` (the owner's file inlined too: br-lan TCP 22 open),
  plant `guard.noreorder` (its render: the owner's drop closes TCP 22 on br-lan). **Limit:** an owner's own
  nftables base chain with an earlier hook priority (outside fw4's table) can still drop before it; the
  guard does not look at nftables outside its include.
- **Minor:** the boot text test also finds `service network|netifd`, `/etc/init.d/netifd`, a command after
  `sh -c`, `nohup`, `setsid`, `nice` or `timeout N`, `kill ... 1`, any `/proc/sysrq-trigger`, and `read -t`.
  Text plants: `service network restart`, `/etc/init.d/netifd restart`, `sh -c reboot`, `nohup reboot`,
  `kill -TERM 1`, `echo b >/proc/sysrq-trigger`, `timeout 5 sleep 9`, `read -t 30 x`.
- The render cases moved to `guard-render-cases.sh` (sourced; `guard-cases.sh` stays under 500 lines).
  `inline` on the PC now replaces every include line by its file from the rootfs copy.

- **A flaw of my own test, found in this round:** the PC side read each render's include file from the
  rootfs copy at the end of all cases, not as it was when fw4 printed; the plant `guard.fixdev` showed it
  (its render held, because the file read was the last case's). The render cases now save every included
  file at the time of the print (`/test/out/guard-<case>.inc/<path>`), and a missing one ends the
  self-test. In round 2 every render case wrote the same one-line file, so the round-2 matrices loaded the
  right text; the owner's include did not exist then.

#### Where round 3 ran (PC, user namespace + chroot into the 22.03.7 rootfs copy; no guest, no device)

| Command | Result |
| :--- | :--- |
| `tools/router/guard-selftest.sh --rootfs <rootfs>` (`setsid`) | exit 0 after 2295 s, 161 PASS: 7 render matrices `ssh-on-the-cable-only-*` (base, lan-reject, wan-first, lan-disabled, lan-lowercase, lanfix-on-wan, owner-drop-first), 27 text plants, 24 case plants, 4 render plants (nossh x2, fixdev, noreorder) |
| `tools/analyse.sh cleancode scriptrules shellcheck` | all ok |
| `tools/scan.sh tree` | ok |

The full `hotplug-selftest.sh` was not run again: round 3 changed only this package's files (the guard,
`guard-cases.sh`, `guard-render-cases.sh`, `guard-selftest.sh`) and the brief and notes; the earlier run
before the fix of the render inlining (2422 s) failed only in `plant-guard.fixdev-render-lanfix-on-wan`.

### Round 4 (2026-11-22): the recheck of 0ce7f80

The major of round 3 confirmed fixed; three minors:

1. **Limit in brief 4.7** now also names an owner's include (`table-append`, `ruleset-append`, or any) that
   inserts a rule at the top of fw4's input chain; the guard does not read the owner's nftables text.
2. **The LAN device check** (`lan_dev_ok`) no longer compares interface names. A device is refused when it
   is `wlan0` or `mob0`, the device of any interface but `lan`, `lan6`, `lanfix` and `loopback`, or the
   WAN device or WAN switch VLAN device of `/etc/board.json` (`jsonfilter`, when the file is there). The
   device must also be a bridge of the network configuration none of whose ports is refused, where a
   device a zone with `input` other than `ACCEPT` lists (case-insensitive; the uplink zones list theirs,
   U-R10) also counts as refused, or `board.json`'s LAN device. **Not done as asked:** refusing the bridge
   itself when a REJECT zone lists it. The first run did that and failed the render matrices `lan-reject`
   and `wan-first` (no rule, TCP 22 closed on `br-lan`): a REJECT zone listing the LAN bridge is the very
   state of B1 the rule exists to override. Case `ssh-written-though-lan-zone-rejects`, plant
   `guard.zonebridge` (the bridge refused by zone) fail it. So `eth0.3`, a VLAN named by hand, is refused without any switch
   configuration to read. The same check now gates `lanfix`: with a refused device neither 192.168.243.1
   nor the rule is written, and both are logged. Cases `ssh-lan-device-is-an-uplink-refused`,
   `-on-a-renamed-wan-refused`, `-on-a-deleted-wan-refused`, `-a-bare-vlan-refused`,
   `ssh-lan-bridge-with-an-uplink-port-refused`; render `lan-on-renamed-wan` (WAN 22 closed); plants
   `guard.anylandev` and `guard.oldlandev` (the check of 0ce7f80; its render opens WAN port 22).
   Not read: the switch configuration itself (`switch_vlan` sections); a VLAN of the WAN port is refused
   because it is no bridge, not because its port is known.
3. **Boot text:** also `timeout` with options, `eval`, a command held in a variable (after a separator, or
   at a line start with an argument; a line that only names a variable is a line of a text, as in the
   uci batches), `killall`, `pkill`, `while :` and `while true`, `wait`, `firstboot`, `jffs2reset`. Text
   plants for each. One line of the guard's own awk (`|| $i > 255`) read as a command in a variable and was
   written `|| 0 + $i > 255`.

#### Where round 4 ran (PC, user namespace + chroot into the 22.03.7 rootfs copy; no guest, no device)

| Command | Result |
| :--- | :--- |
| `tools/router/guard-selftest.sh --rootfs <rootfs>` (`setsid`) | exit 0 after 3096 s, 181 PASS: 8 render matrices (round 3's 7 and `lan-on-renamed-wan`), 37 text plants, 27 case plants, 5 render plants (nossh x2, fixdev, oldlandev, noreorder) |
| `tools/analyse.sh cleancode scriptrules shellcheck` | all ok |
| `tools/scan.sh tree` | ok |

A run before the correction of point 2 (the bridge refused for being listed in a REJECT zone) failed the
matrices `lan-reject` and `wan-first`, as described above. The full `hotplug-selftest.sh` was not run
again (only this package's files changed).

### Round 5 (2026-11-22): the recheck of b8e6302, the last round

- **A (regression fixed):** `lan_dev_ok` no longer needs a readable firewall configuration; without one it
  leaves out the zone part only (the interface and `board.json` refusals stay). Cases
  `lanfix-restored-without-firewall`, `lanfix-restored-with-a-broken-firewall`; plant `guard.fwgate`.
- **B:** with a refused LAN device the guard removes its own include file and section (file first; word
  `ssh-removed`, log line "removed ssh rule: the LAN device may be an uplink device"). Case
  `ssh-stale-rule-removed` (the checker's repro: include there, `board.json` there, `eth0.2` added to the
  bridge's ports, zone `lan` REJECT); every refused case now asks for the removal. Plant `guard.keepinclude`.
- **board.json fixture:** `tools/router/guard-board.json`, the file the image's `board_detect` writes for
  the TL-WR1043ND v1 (from the checker's run). Cases `board-lan-device-taken` (its LAN device `eth0.1`, no
  bridge: the early return), `board-network-wan-refused` and `board-switch-wan-refused` (each with only one
  of the two `jsonfilter` paths naming `eth0.2`; the device is otherwise a bridge no other rule refuses).
  Plants `guard.boardlan`, `guard.boardnet`, `guard.boardswitch` (a wrong path each).
- **C:** the accepted limits are in brief 4.7. Boot text also: `until false`, `until :`, `for ... in
  $(seq ...)`, `mtd erase|write|jffs2write|unlock`, with plants.
- `guard-cases.sh` gave its ssh cases to `guard-ssh-cases.sh` (sourced; both under 500 lines).

#### Where round 5 ran (PC, user namespace + chroot into the 22.03.7 rootfs copy; no guest, no device)

| Command | Result |
| :--- | :--- |
| `tools/router/guard-selftest.sh --rootfs <rootfs>` (`setsid`) | exit 0 after 4568 s, 197 PASS (42 text plants, 32 case plants, 5 render plants, 8 render matrices) |
| `tools/analyse.sh cleancode scriptrules shellcheck` | all ok |
| `tools/scan.sh tree` | ok |

A first run failed the eight refused cases only on the count of log lines (the removal line was not
counted as a change); `guard_case` now counts `repaired` and `removed` lines. The full
`hotplug-selftest.sh` was not run again (only this package's files changed).

