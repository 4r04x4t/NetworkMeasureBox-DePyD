# F-06b implementer's notes: namespaces

Part F-06b of the accepted brief `docs/briefs/F-06.md` (section 12): `nl`, `netns` (user, network, mount and time
namespaces; `Users` with the second `execve`; a fresh `sysfs`; the isolation tests; `SmallFS`; box mode; N-arm),
topologies and counters. Branch `pkg/F-06b` from `pkg/F-06a` `283ab13` plus the integrator's gate commits (run N,
`hermeticcheck` step, leftovers, clock jumps, not-run table, `golang.org/x/sys` v0.50.0). Until review round 1 F-06a's
code was used as it is; in fix round 2, by the orchestrator's decision (F-06a accepted and merged into main at
`be73acc`), F-06a's files were changed at the cause of findings: section 8 lists each file, why, and its test. Written 2026-11-12 on the development PC (Windows, WSL2 Ubuntu 24.04, Linux 6.18
WSL2 kernel, 4 threads, about 1.8 GB RAM, `NMB_GATE_JOBS=1`, `GOFLAGS=-p=1`).

## 1. What is where

| Folder | Content |
| :--- | :--- |
| `internal/testbed/nl` | the test bed's own netlink writer and reader (5.4.3, decision Q6): veth with the peer made directly in another namespace, bridge (VLAN filtering on or off), dummy, 802.1Q VLAN and macvlan on a parent link (`kinds.go`; parent, VLAN id, macvlan mode and VLAN filtering read back), up and down, master, moving a link, addresses (IPv6 with `IFA_F_NODAD`), routes with metric, `IFLA_STATS64`, `IFLA_CARRIER`, a netem root qdisc (`TCA_NETEM_LATENCY64`/`JITTER64`, loss, duplication, reordering, rate), and an nf_tables transaction (table, base chain, rules from a small vocabulary: input link, layer-4 protocol, destination port, accept/drop or reject). Byte order through an explicit `binary.ByteOrder` (`NativeEndian` on a socket), addresses and nfnetlink values big-endian |
| `internal/testbed/netns` | `Run` (the bed), `Bed` (builders: `Node`, `Cable`, `Bridge`, `VLANBridge`, `Dummy`, `VLAN`, `Macvlan`, `Addr`, `Route`, `RouteMetric`, `Pull`, `Plug`, `Impair`, `Counters`, `Tap`, `Nft`, `NftTables`, `SmallFS`, `AsUser`, `InTimeNS`, `ArmProbes`), `Node` (`Do`, `Child`, `Exec`, `Sysctl`, `Links`, `Link`, `Routes`, `FD`, `OpenPing`, `Ping`; the raw `RT` socket is a test hook only, review round 1), `Watch`, `AssertTrafficOn`, `AssertNoTrafficOn`, the topologies `Lan`, `RouterBox`, `BridgeBox`, `TwoUplinks`, `RogueDHCP`; `proc.go`: the bed's processes end with it (the bed is the init of a PID namespace of its own, fix round 2) |
| `internal/testbed/netns/armprobe` | the ARM helper of run N-arm (built for arm64 and arm v7 by the gate, started by the amd64 bed in a node) |
| `internal/testbed/netns/testdata/firewall-sample.json` | the made-up rule set of `TestFirewallCriteriaExpressible` (not N-02's) |

How a bed is made (5.4.1): in the test process `netns.Run` refuses real root (KF-0001; the real uid comes in
through `entry`, so `TestRefusesRealRoot` drives this very path with a faked uid 0), fills the marker (its ids,
its user and network namespace ids), runs the child-side check on **itself with that marker** and requires it to
refuse (the marker alone is never trusted), then re-executes the test binary with `-test.run=^Name$ -test.count=1
-test.v` and `CLONE_NEWUSER|CLONE_NEWNET|CLONE_NEWNS|CLONE_NEWPID`, `Pdeathsig` SIGKILL. One user: Go's `UidMappings`/`GidMappings`
(0 to the caller). `Users(n)`: no Go maps, the child starts unmapped and blocks on descriptor 3; the parent runs
`/usr/bin/newuidmap <pid> 0 <uid> 1 1 <start> <count>` and the same `newgidmap` (empty environment, numeric
arguments; exactly `n-1` subordinate ids, review round 1), then releases it; the child checks its maps, records its `CapEff` and re-executes itself (the second
`execve`). The child checks, before its first change: user and network namespace differ from the parent's, its
network namespace is owned by its own user namespace (`NS_GET_USERNS`, `ioctl_nsfs(2)`; a refusal means an owner
outside, so "not owned"), its `uid_map` and `gid_map` are exactly the bed's map and never `0 0 4294967295`. Then it
makes the mount tree private, mounts a fresh `sysfs` on `/sys` and a fresh `proc` on `/proc` (its own PID
namespace's), mounts its own scratch tmpfs on `/dev/shm`, and its own network namespace becomes node `bed` with `lo`
up. After the test's function returned the child prints `NMB-BED-RAN test=<name>`. The parent reports the child's
own result: `--- PASS` with that line and no skipped subtest passes (a subtest that ended not run makes the test not
run, a skipped subtest without a not-run line fails it),
`--- SKIP` with its `NMB-NOT-RUN` line is taken over as not run, anything else fails; the child's output is relayed
with every line prefixed `bed| ` and its markers renamed, so neither `test2json` nor `tier.Report` reads them as the
parent's.

Nodes are network namespaces made with `unshare(CLONE_NEWNET)` on a locked thread and held by a descriptor; each
gets `lo` up, `net.ipv6.conf.default.addr_gen_mode=1` (no link-local addresses, so a quiet cable counts zero) and
`ping_group_range` `0 <users-1>` (the bed's mapped gids; `0 0` with one user). The bed's process is the init (pid 1)
of its own PID namespace: a program that detaches inside the bed becomes the bed's child, and when the bed ends
normally every process still under it is killed and reaped and the test fails with the list; when the bed ends any
other way (a crash, a test timeout, its `Pdeathsig` when the test process is killed) the kernel kills everything left
in its PID namespace (`pid_namespaces(7)`), so nothing it started keeps its namespaces alive. `Node.Do` runs on a new goroutine locked to its thread, joins the
node with `setns` and goes back; a thread that cannot go back is never unlocked, so Go ends it.

## 2. Where this differs from the brief, and why

1. **`SmallFS` is `Bed.SmallFS(size)`, not `host.SmallFS(t, size)`**: it needs the bed's mount namespace, and `host`
   is F-06a's package (F-06a's notes, section 4, left it to F-06b). It mounts a sized tmpfs under the bed's
   `/dev/shm` and unmounts it at cleanup.
2. **Role children instead of closures across processes.** `tb.AsUser(uid, fn)`, `tb.WithTimeNS(offsets)` and "a
   child process started inside the node" are `b.AsUser(uid, role)`, `b.InTimeNS(uptime, role)` and
   `n.Child(role)`, where the role's function is given as `netns.Role(name, fn)` to `netns.Run`. A closure cannot
   cross into another process, and the shape rule allows nothing but `tier.Need` and one `netns.Run` at a test's
   top level. A role child is the test binary started **through its descriptor** (`/proc/self/fd/4`): a second user
   of the bed may run the file but cannot walk the test's private 0700 folders. Its `TMPDIR` is a folder of the
   bed's scratch tmpfs owned by that uid, its working folder `/`, its data comes back on descriptor 3.
3. **The time namespace offsets** are written to `/proc/<tid>/timens_offsets` of the locked thread that made the
   namespace: `/proc/thread-self` has no such file and `/proc/self` is the main thread's (found by the first run;
   `time_namespaces(7)`). The thread waits for its child and then ends with its goroutine (it is never unlocked, its
   "time namespace for children" stays changed).
4. **`TestRefusesInitialUserNamespace` reads what the parent found; `TestMarkerAloneNotTrusted` also starts
   processes with a marker.** Their code may not run outside the bed (shape rule), so `netns.Run` itself runs the
   child-side check in the test process with the bed's marker and hands the findings to the bed
   (`Bed.ParentFindings`): in run N they are `same-user-namespace, same-network-namespace, initial-user-namespace,
   unexpected-id-map`. Since review round 1 `TestMarkerAloneNotTrusted` also starts, from inside its bed, the test
   binary with a bed marker and no bed (`ForgedMarkerChild`, a test hook): in the bed's own user and network
   namespaces, which the marker names as the parent's; in namespaces of its own with a map that is not the bed's;
   and as a Users child waiting for its maps. Each gets past every check but the one it proves, and must exit 1
   with that check's refusal (the namespace check, the map check, the map check after the maps were written). A
   process in the initial user namespace cannot be made without root, so the initial map itself is proved by the
   parent's own findings and by `TestChildCheckFindings` on recorded inputs. `TestRefusesRealRoot` drives `Run`'s
   whole path outside a bed with a faked real uid 0.
5. **`TestNodeAllowsDatagramICMP` is two tests**: it, and `TestNoUnprivICMPKeepsItOff` for `NoUnprivICMP()`. Inside
   a one-user bed the range cannot be switched off again (`1 0` is `EINVAL`: gid 1 is not mapped).
6. **`TestImpairDelay` reads the kernel's own round trip** (`TCP_INFO` `tcpi_rtt`, measured by the kernel on its
   monotonic clock) over the impaired cable and over a plain one in the same bed; the test reads no clock
   (`hermeticcheck` refuses `time.Now` in tests).
7. **Deterministic refusals**: `nl` has the nf_tables `reject` expression (TCP reset, ICMP port unreachable), so "does
   not reach" in `TestNftInNamespace` and `TestFirewallCriteriaExpressible` is an immediate `ECONNREFUSED`, never a
   wait for a timeout. The kind `nft-reject` (module `nft_reject_inet`) is in the box-mode module table.
8. **The refused-namespace cases run for real inside the bed.** `TestUsersNotRunWhenNewuidmapRefused`: a role in a
   user namespace nested in the bed and mapped back to the caller (F-00's wrapper shape) runs the parent's whole
   path for `Users(2)` on a `host.Recorder`; `newuidmap` exits with `write to uid_map failed: Operation not
   permitted`, the result is "not run: newuidmap-write-refused-eperm" with that message. `TestNotRunWhenUser
   NamespacesRefused`: a role as uid 0 of a nested namespace sets its `user.max_user_namespaces` to 0 and runs the
   start path; the clone fails with `ENOSPC`, the result is "not run: user-namespaces-refused" with the errno (a
   sandbox gives `EPERM`; `TestCloneRefusedErrnos` covers the errnos). A nested role's check keeps the parts that
   keep it off the host (not the parent's namespaces, not the initial map) and drops the two that differ by design.
9. **Topologies take the bed** (`netns.RouterBox(b, clients)`), not `t`, because they are built inside the bed. Added
   beside the five of 5.4.2: the tunnel peer behind the internet node (in `RouterBox`) and the proxy-client case.
   Addresses: box WAN link `192.0.2.0/28`, second uplink `192.0.2.16/28`, LAN `192.0.2.128/25`, ISP side
   `198.51.100.0/24`, server `203.0.113.1/32` on the internet node's `lo`, tunnel peer `203.0.113.128/25`.
   `Addr` and `Route` refuse addresses that are not reserved.
10. **N-arm uses its own probe**, `internal/testbed/netns/armprobe`, not the ARM build of the test binary, so the
    ARM side needs no part of the bed's own check (whether QEMU user mode passes `NS_GET_USERNS` through was not
    tried). The probes come from `NMB_TESTBED_ARM_PROBES` (absolute paths; the ELF header must say AArch64 or ARM);
    unset, the test is "not run: knob-unset". Started with `Node.Exec` from a thread in the node, they run under
    `qemu-*-static` through the kernel's binfmt handler (flags `POF` on this PC).
11. **Not built**: bonding, IFB and WireGuard links (5.4.4 lists them as what the PC kernel gives, not as builders
    of 5.4.2 or kinds of 5.4.3), IPv6 tests on the kernel (the encoder writes IPv6 addresses; no IPv6 ping helper).
    VLAN filtering on bridges, dummy, macvlan and VLAN links were cut in the first round and are built since review
    round 1.
12. **Box mode** is the module check plus `tier.Need`'s box scope (F-06a's `TestBoxScopeRunsOnlyBoxFeature`). With
    `NMB_TESTBED_ALLOW_MODULE_LOAD` unset (anything but `1` or unset is an error, and `1` together with
    `NMB_TESTBED_ON_BOX` is refused) every builder that would make the kernel load a module first checks
    `/proc/modules` and `/lib/modules/<release>/modules.builtin` and ends the test "not run: module ... not loaded"
    before making anything. Every netns test of this package except the ARM one declares `tier.Feature("box")`, so
    box mode runs the tier's own tests (36). The PC gate proves it in run N-box (below); the end-to-end proof as the
    unprivileged guest user is `TestNetnsBoxModeInGuest`, guest tier, part F-06c.
13. **Beyond the brief, from review rounds 1 and 2**: the bed's own PID namespace and the end of every process
    with its bed (5.4.7 "each namespace is removed when its test ends"; the brief names no mechanism; round 1 used
    child subreapers, which a test timeout or a killed test process got past); a `Users` bed maps exactly the
    `n-1` subordinate ids it needs (5.4.1 says "count at most 65,536"; least privilege); a program started with
    `Node.Exec` gets no descriptor 3 and writes into a file, so a process it leaves in the background cannot hold
    the bed up; the gate runs N-box and N-arm (5.10 point 1 names N and the optional N-arm).
    `TestNoProcessOutlivesTheBed` and `TestNothingOutlivesADeadBed` run `/bin/sh` (and `/bin/sleep`) by absolute
    path through `Node.Exec` (programs that are not ours, as 5.4.2 foresees for engines): the tests need a program
    that detaches, and the test binary cannot fork without exec in a test file. Since fix round 2 both have
    `system` rows in `docs/DEPENDENCIES.md` and are named in `hermeticcheck`'s allowed-place reason.

## 3. Test ids of the brief and the tests that prove them (this part)

| Id / fault / item | Tests (tier) |
| :--- | :--- |
| REQ-RM-1353, REQ-TS-0199, REQ-WP-0047: own namespaces, isolation (5.4.1 point 3) | `TestNoHostInterfaceVisible`, `TestNoHostRouteOrPacketLeaves`, `TestMarkerAloneNotTrusted` (with processes started with a bed marker and no bed, review round 1), `TestRefusesInitialUserNamespace` (netns); `TestChildCheckFindings`, `TestMarkerRoundTripAndRefusals` (unit) |
| KF-0001, REQ-DV-0006, REQ-DV-0012 (the netns half) | `TestRefusesRealRoot` (unit): `Run`'s whole path outside a bed with a faked real uid 0 fails with the refusal and never reaches the start |
| Builders of 5.4.2, link kinds of 5.4.3 | `TestCableCarriesPing`, `TestNodeAllowsDatagramICMP`, `TestNoUnprivICMPKeepsItOff`, `TestPullShowsNoCarrier`, `TestBridgeForwards`, `TestVLANFilteringBridge`, `TestVLANLinkCarriesItsSubnet`, `TestMacvlanAndDummyLinks`, `TestImpairDelay`, `TestImpairLossDuplicationAndTheWholeSet`, `TestTapInNode` (netns); `TestKindBodies`, `TestMacvlanAndBridgeBodies`, `TestKindBodiesRefused` (unit, `nl`) |
| 5.4.7 "each namespace is removed when its test ends" | `TestNoProcessOutlivesTheBed` (netns): a detached process is adopted by the bed and ended; a bed that ends with one fails its test. `TestNothingOutlivesADeadBed` (netns, fix round 2): a nested bed that dies without its clean-up while a background shell holds its standard output leaves nothing, and its wait returns; the gate's `nmb_bed_leftovers` after runs N-box, N and N-arm (self-test case `bedleftover`) |
| REQ-RM-1102, 5.4.6 reserved values in the bed | `TestBedTakesReservedValuesOnly` (netns, fix round 2): cable ends get two different MACs of `02:00:00`; `Addr` and `Route` refuse private, loopback and non-reserved gateways |
| The bed ran the test's function (fix round 2) | `TestRunInBedCallsTheFunction`, `TestReportChildUsesTheChildsResult` (unit); every netns test (no `NMB-BED-RAN` line, no pass) |
| REQ-TS-0177, REQ-CT-0014 (helpers; the real device is P-13's) | `TestCountersCountBytes`, `TestAssertTrafficOnCable` (netns) |
| F-04c T-IPC-2, `Users` with the second `execve` | `TestSecondUserPeerCred`, `TestUsersReexecGetsCapabilities` (netns) |
| 5.4.1 point 4, not-run reasons | `TestUsersNotRunWhenNewuidmapRefused`, `TestNotRunWhenUserNamespacesRefused` (netns); `TestUsersNotRunWithoutSubordinateIds`, `TestUsersNotRunWithoutNewuidmap`, `TestUsersPlanFromSubordinateFiles`, `TestNewuidmapRefusalClassified`, `TestCloneRefusedErrnos` (unit) |
| 5.1.4, catalogue row 7 for programs that are not ours | `TestTimeNamespaceUptime` (netns) |
| F-04b T-PRUNE-2 | `TestSmallFSFillsAtSize` (netns) |
| F-04d 4.15 † nf_tables in a user-namespace netns | `TestNftInNamespace` (netns); `TestNftBatchShape` (unit) |
| REQ-RM-1464, REQ-CL-0212 (F-06's part; N-02 proves) | `TestFirewallCriteriaExpressible` (netns) |
| REQ-RM-1354, REQ-RE-0201 | `TestRouterBoxTopology`, `TestBridgeBoxTopology` (netns) |
| REQ-RE-0214, REQ-RE-0215 | `TestTunnelPeerTopology`, `TestProxyClientTopology` (netns) |
| REQ-RM-0183 (netns half) | `TestTwoUplinksFailover`, `TestUsbUplinkMatchesFakesysTree` (netns; F-06a's `fakesys.TestFakeUsbUplinkFacts` is the tree half) |
| REQ-TS-0200, REQ-CL-0330 (topology and the 0.0.0.0-to-broadcast shape; the DHCP fakes are F-06d's) | `TestRogueDHCPTopology` (netns) |
| 5.4.7 box mode, REQ-CL-0057 (F-06's part) | `TestModuleCheckRefusesUnloadedKind` (every builder that would load a module), `TestModuleCheckAllowsLoadedKind` (netns); `TestHaveModuleFromFiles`, `TestAllowModuleLoadKnob` (unit); the gate's run N-box: the 36 box tests in box mode, no module loaded, the PC unchanged |
| Q4, F-04e 6.4 (run N-arm) | `TestArmBinaryInHostMadeNamespace` (netns; the gate's run N-arm builds the probes); `TestProbeRefusesBadArguments` (unit) |
| REQ-RM-1017 | `TestNlEncodeNativeOrder` (golden bytes for a little- and a big-endian host), `TestParseRoundTripAndRefusals`, `TestNetemBody`, `TestExtAckEchoedLengthNear2GiB` (unit); the arm v7 runs E/F run them on a 32-bit CPU |
| REQ-RM-1078 | `FuzzNetlinkReply` (seeds run in every test run; F-00's `fuzz.sh` fuzzes it) |
| REQ-RM-1167, KF-0047, catalogue row 9 | `TestCatalogue09LinkListFromFreshNamespace` (netns) |
| The bed's own reporting | `TestReportChildUsesTheChildsResult`, `TestRelayAndChildNotRun`, `TestOptionsValidated` (unit); `TestErrorWithExtendedAck`, `TestBatchCommitErrorOnFirstMessage`, `TestDumpEndErrorAndInterrupted` (unit, `nl`) |

Totals after fix round 2: 69 test functions in `nl`, `netns` and `armprobe` (68 `Test`, 1 `Fuzz`): 39 of the
namespace tier (all in `internal/testbed/netns`, listed by `hermeticcheck -list-tier netns`; 38 of them also
`tier.Feature("box")`, two `tier.Feature("users")`), 30 of the unit tier. Every netns test is `tier.Need(t, tier.Netns, ...)` plus one `netns.Run`; in runs A-G they are reported as not
run with `tier-not-in-run`, and run B checks that each of them is in run N's list.

**Each isolation claim was planted once** (the fault put into the code, the test run, seen failing, the fault taken
out, the tests passing again; all on this PC in run N's context, 2026-11-12 09:0x-09:2x UTC):

| Planted fault | Failing test and what it said |
| :--- | :--- |
| no fresh `sysfs` | `TestNoHostInterfaceVisible`: `/sys/class/net in the bed: [bond0 dummy0 eth0 ifb0 ifb1 lo], want [lo v0]` |
| no `CLONE_NEWNET`, the namespace check on | every bed: `refused before any change: unreadable`; after the `NS_GET_USERNS` change, run again: `refused before any change: same-network-namespace, network-namespace-not-owned` |
| no `CLONE_NEWNET`, the namespace check off | the kernel refuses the bed's `sysfs` mount (`operation not permitted`): the bed is not made |
| the initial-map check off | `TestRefusesInitialUserNamespace`: `found [same-user-namespace same-network-namespace unexpected-id-map], want initial-user-namespace` |
| the child-side check returns nothing | `TestMarkerAloneNotTrusted`: `refused: the test process already passes the bed's own check` |
| the move target a namespace the bed owns | `TestNoHostRouteOrPacketLeaves`: `moving v0 ...: <nil>, want EPERM` (the assertion is live) |
| no second `execve` | `TestUsersReexecGetsCapabilities`: `making the mount tree private: operation not permitted` |
| `AsUser` without the credential | `TestSecondUserPeerCred`: `SO_PEERCRED uid 0, want uid 1` |
| no time namespace | `TestTimeNamespaceUptime`: `"192721.68", want 30 s and a little more` |
| `SmallFS` without its mount | `TestSmallFSFillsAtSize`: `wrote 2097152 bytes, then <nil>` |
| the EPERM classification off | `TestUsersNotRunWhenNewuidmapRefused` failed |
| no netem | `TestImpairDelay`: `RTT over the impaired cable 352µs, want at least 150ms` |
| no `ping_group_range` | `TestNodeAllowsDatagramICMP`: `permission denied` |
| `Pull` does nothing | `TestPullShowsNoCarrier`: `carrier after the cable was pulled` |
| a bridge without its second port | `TestBridgeForwards`: `0 replies` (and the real-time guard after 20 s) |
| the firewall rules not applied | `TestFirewallCriteriaExpressible`: `internet to TCP 22: <nil>, want connection refused` |
| the nft rule left out | `TestNftInNamespace`: `with the rule: <nil>, want ECONNREFUSED` |
| routes over a link without carrier kept | `TestTwoUplinksFailover`: `usb0 carried 0 bytes` |
| the module check off | `TestModuleCheckRefusesUnloadedKind`: `skipped false` |
| header length always native | `TestNlEncodeNativeOrder`: the big-endian case |

Two faults of my own were found by the tests and fixed in the commits that say so: `nl` reused one receive buffer, so
the acknowledgement overwrote the messages of a reply (every bed failed); and the parent took a `NMB-NOT-RUN` line in
the output of a child that **passed** as the child's result (run N's `testbed.tsv` showed
`TestModuleCheckRefusesUnloadedKind` as not run; `TestReportChildUsesTheChildsResult` now holds it).

The PC's own interfaces were `bond0 bonding_masters dummy0 eth0 ifb0 ifb1 lo` before the work and after every run, and
run N's log says "the PC kept its interfaces and loaded modules": the modules F-06b's kinds need (`bridge`,
`sch_netem`, `tun`, `nft_reject_inet`; `veth` and `nf_tables` are built in) were already loaded, so the accepted
module side effect of 5.4.4 did not occur in these runs.

## 4. Not done in F-06b, and why

- **`TestNetnsBoxModeInGuest`**: guest tier, F-06c (it can now run the tier's own 36 box tests).
- The kinds and IPv6 cases of section 2 point 11.
- The fakes that run on the topologies (DHCP, PPPoE, DNS, HTTP, ICMP responder on a raw socket, 5.5) are F-06d's;
  `RogueDHCP` and `RouterBox` are their nodes.
- The Pi 4 budget of 5.9 (unit-tier helpers within ten times the amd64 time under arm64 user mode): not measured
  beyond the gate's step times.

## 5. Requests to the orchestrator and the integrator (shared files)

1. **Done in review round 1** (acting for the integrator on `tools/*.sh`): run N-arm is wired as asked here. Was: **Wire run N-arm** in `tools/test.sh` (5.4.4, 5.10 point 1 last sentence): build
   `./internal/testbed/netns/armprobe` with `CGO_ENABLED=0` for `GOARCH=arm64` and `GOARCH=arm GOARM=7` into
   `$NMB_OUT`, then from the plain process, like run N: `NMB_TESTBED_ARM_PROBES=<arm64>,<armv7> NMB_TESTBED_TIERS=netns
   NMB_TESTBED_ALLOW_MODULE_LOAD=1 GOPROXY=off GOFLAGS=-mod=readonly nmb_hermetic go test -json -count=1 -run
   '^TestArmBinaryInHostMadeNamespace$' ./internal/testbed/netns`, through `tierreport check -mode netns`; label `PC
   amd64 bed, arm64 and arm v7 probes under QEMU user mode (N-arm)`. Add `NMB_TESTBED_ARM_PROBES` to
   `nmb_testbed_knobs` (dropped from the caller, set only by N-arm) and a row in `docs/DEVELOPMENT.md` (binfmt with
   the `F` flag is needed; this PC has `POF`).
2. **`hermeticcheck` allowed-place reasons** (`tools/hermeticcheck/allowed.go`, F-06a's file): the
   `internal/testbed/netns` non-test entry should also name `NMB_TESTBED_ARM_PROBES` and `Node.Exec` (programs that
   are not ours, by absolute path, in a node); the netns test entry should also name `/proc/self/status`
   (`TestUsersReexecGetsCapabilities`) and `/proc/uptime` (`TestTimeNamespaceUptime`). The rules relaxed stay the
   same.
3. **A gap in `hermeticcheck`'s real-clock list**: `unix.ClockGettime`, `syscall.Gettimeofday` and
   `unix.Gettimeofday` are not on it. F-06b uses `unix.ClockGettime` in two places on purpose: `newTimeNS` (the
   offsets of a new time namespace are "target minus now") and the role of `TestTimeNamespaceUptime` (the clock of the
   time namespace is what that test measures). Proposed: add them to the list, with an allowed entry for
   `internal/testbed/netns` (both file kinds) and that reason.
4. **Done in review round 1.** Was: **`docs/DEVELOPMENT.md`**: the namespace tier also needs `/dev/shm` (the bed mounts its own tmpfs over it inside
   its mount namespace) and `/proc/<tid>/timens_offsets` (time namespaces, Linux 5.6 or later).
5. **`docs/DEPENDENCIES.md`**: `golang.org/x/sys` stays `test only`: `internal/testbed/nl`, `netns` and `armprobe`
   import it, no product package does, and `depcheck nmbd` sees no test-only module in `nmbd` (gate result below).
6. **Done in review round 1** (two lines under Added). Was: **CHANGELOG** (Added): "Test bed, part two: every network test in user, network and mount namespaces of its own
   that refuse to start outside them, nodes joined by virtual cables, bridges, delays and byte counters, a second
   user, a time namespace, a small file system, nf_tables, the standard topologies, and an ARM check inside the
   namespaces."
7. **F-04**: F-04d 4.15 † (nf_tables in a user-namespace-owned network namespace) is confirmed in the gate by
   `TestNftInNamespace` in run N.
8. **Done in fix round 2 (section 8).** Was: **`hermeticcheck`, the arguments of `netns.Run`** (F-06a's `tools/hermeticcheck/tests.go`, `checkNetnsShape`;
   security finding 3 of review round 1, blocking for the run-N isolation claim): Go evaluates every argument of
   `netns.Run` in the test process, in the host's network namespace, before the bed exists; the rule checks only
   that the second statement is a call to `netns.Run`. Proposed rule: the arguments are the test's own `t`, one
   function literal, and option calls `netns.Users(<integer literal>)`, `netns.Role(<string literal>, <function
   literal>)` and `netns.NoUnprivICMP()`, nothing else (no identifier, no other call, no conversion); test data with
   the verifier's `hostView(t)` and dial-in-argument cases. F-06b cannot close this from its side: no run-time
   check can see code that ran before `netns.Run` was entered.
9. **Done in fix round 2 (section 8).** Was: **`hermeticcheck`, how a test declares its tier** (gate finding 1 of review round 1): `-list-tier`, the shape
   rule and `checkBareSkip` see only a literal top-level `tier.Need(t, tier.Netns, ...)`. Proposed: `tier.Need` is
   allowed only as the first top-level statement of a test function with `t` and `tier.*` selector or call
   arguments; anywhere else (a helper, a block, a variable argument) it is a finding; and a test that calls
   `netns.Run` without such a `tier.Need(..., tier.Netns, ...)` is a finding (security minor 7). Until then F-06b's
   run-time backstop holds: run B's `tierreport declared` fails when a test that declared the netns tier at run time
   is missing from run N's list (gate self-test case `netnsunlisted`).
10. **Done in fix round 2 (section 8).** Was: **`hermeticcheck`, `golang.org/x/sys/unix` names** (gate minor 3, replaces request 3): realclock also
    `unix.ClockGettime`, `unix.Gettimeofday`, `unix.Time`, `syscall.Gettimeofday`; exec also `unix.Exec`; getenv
    also `unix.Getenv`. Allowed for `internal/testbed/netns` (both file kinds): `unix.ClockGettime` (the offsets of a
    new time namespace in `newTimeNS`; the role of `TestTimeNamespaceUptime`, whose clock is what it measures).
11. **Done in fix round 2 (section 8: the reasons; the rules stay relaxed per place).** Was: **`hermeticcheck` allowed-place reasons** (replaces request 2; contract minor 10, gate minor 13): the non-test
    entry of `internal/testbed/netns` also reads `NMB_TESTBED_ON_BOX` (to refuse module loading in box mode) and
    `NMB_TESTBED_ARM_PROBES`, runs programs that are not ours by absolute path in a node (`Node.Exec`), and reads
    `/proc/self/task/*/children` and `/proc/<pid>/stat` (its own child processes); its test entry also reads
    `/proc/self/status`, `/proc/uptime`, `/proc/sys/net/ipv4/ping_group_range`, `/proc/<pid>/stat` and `/proc/<pid>`
    and runs `/bin/sh` through `Node.Exec` (`TestNoProcessOutlivesTheBed`). Brief 5.8 lists strings per place; the
    checker relaxes whole rules per place, so it accepts these today; per-string entries would make the list exact.
12. **Done in fix round 2 (section 8).** Was: **`tier.Report`, profile and kernel of a not-run row** (F-06a's `internal/testbed/tier/report.go`; contract
    minor 11, REQ-CT-0002): a test that printed its `NMB-TIER netns` line and then ended "not run" (`tier.NotRun`
    after `tier.Need`, as the ARM test without its knob) gets a row without profile and kernel; the row could take
    them from the test's own tier line.
13. **Done in fix round 2 (section 8).** Was: **`clock.TestNoRealSleep` under QEMU user mode** (F-06a's `internal/testbed/clock/clock_test.go`): the second
    gate of review round 1 (13:09-13:33 UTC, `98f8243`, another agent's gate on this PC at the same time) failed run E with
    `100 virtual hours took 1.000070885s of real time`, against the 1 s bound of brief section 6, under
    `qemu-arm-static`; the third gate passed. A bound in real time that the arm v7 emulation of a loaded PC can
    just miss; a margin for runs under QEMU (or a bound in virtual operations) would keep it from flaking.

## 6. Gate result

Round 1 (implementation), `NMB_GATE_JOBS=1 GOFLAGS=-p=1 tools/gate.sh` on 2026-11-12: first run at `2922386` exit 1
(staticcheck U1000, five gosec findings; fixed in `971a58f`), second run at `971a58f` exit 0 with 72 entries.

Review round 1 (fix round 1), same command, on 2026-11-12, other agents' gates running at the same time:

- **At `e51b4c9`** (12:32-13:06 UTC, tree clean): exit 1, two entries: `selftest:leftover` (run B, now a
  `go test -json` run, printed `nmb_hermetic`'s leftover list before tierreport's stream, outside the 40 lines the
  gate shows of a failed step) and the script entry. Fixed in `98f8243` (runs B, N, N-box and N-arm print their
  stderr last); the case and `testfail` passed alone afterwards.
- **At `98f8243`** (13:09-13:33 UTC): exit 1, one test: run E, F-06a's `clock.TestNoRealSleep` took 1.00007 s
  against its 1 s bound under `qemu-arm-static` (request 13). Every other entry passed, the 28 self-test cases
  included.
- **At `98f8243`, again** (13:33-13:58 UTC, tree clean): **exit 0, all 83 entries of `summary.tsv` rc 0.** Clock
  jump check `clock jumps in 30 s: 0`; `hermeticcheck` "18 packages, no findings".

What ran where in the passing gate:

- **PC amd64, own namespace per test, box mode (run N-box, 9 s):** the 37 netns tests with `NMB_TESTBED_ON_BOX=1`
  and no module loading: 36 passed in beds of their own, `TestArmBinaryInHostMadeNamespace` "not run:
  not-a-box-test"; the PC unchanged.
- **PC amd64, own namespace per test (run N, 6 s):** the 37 netns tests: 36 passed, the ARM one "not run:
  knob-unset"; "every test of run netns printed its tier line"; the PC kept its interfaces and loaded modules.
- **PC amd64 bed, arm64 and arm v7 probes under QEMU user mode (run N-arm, 7 s):**
  `TestArmBinaryInHostMadeNamespace` passed with both probes; the PC unchanged. So the not-run table says "Not
  run: none" over the three files.
- **PC amd64, offline:** runs A (race) and B (shuffled, `Pacific/Chatham`); run B's check: "37 tests declared the
  netns tier at run time; 0 are not in run N's list". Fuzzing 30 s per target, `FuzzNetlinkReply` with its new seeds.
- **QEMU user mode:** runs C and D (arm64), E and F (arm v7): the unit tests of `nl` and `netns`,
  `TestExtAckEchoedLengthNear2GiB` and the `nl` socket-pair tests included. **Compile only:** run G.
- **Gate self-test:** 28 cases, the nine of `tools/selftest-netns.sh` included.
- **Never ran:** run Q and every QEMU system guest (F-06c), `TestNetnsBoxModeInGuest` (F-06c), the history scan
  (before a push only), the namespace tier under the race detector (run N's command is the brief's).
- **Binary sizes:** `nmbd` unchanged (amd64 1,630,368 bytes; arm64 1,573,024; arm v7 1,638,560; mips and mipsle
  1,835,199): no product file imports the test bed.
- The PC's interfaces were `bond0 bonding_masters dummy0 eth0 ifb0 ifb1 lo` before and after; every module the new
  kinds need (`8021q`, `macvlan`, `dummy`) was already loaded, so no accepted side effect occurred in these runs.

Fix round 2, `NMB_GATE_JOBS=1 GOFLAGS=-p=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh` once at `441bafa` (2026-11-13
01:20-01:45 UTC, tree clean, other agents' gates on the PC at the same time): **exit 0, all 87 entries of
`summary.tsv` rc 0** ("gate: exit 0 (0 failed entries)"). Clock jumps in 30 s: 0; `hermeticcheck` "18 packages,
no findings". Run N-box: 38 passed in beds of their own, the ARM test "not run: not-a-box-test"; run N: 38
passed, the ARM test "not run: knob-unset" (the only reason run N accepts); run N-arm: the ARM test passed; after
each of the three "no process of run ... outlived its test" and "the PC kept its interfaces and loaded modules";
"Not run: none" over the three files. Run B: "39 tests declared the netns tier at run time; 0 are not in run N's
list". Runs C-F under QEMU user mode passed, run E (arm v7, `TestNoRealSleep` included) in 50 s. Self-test: 32
cases, the four new ones (`netnsnotrun`, `netnssubnotrun`, `bedleftover`, `netnsarmfail`, the last on its failing
path, the PC has the binfmt handlers) included. `nmbd` sizes unchanged (amd64 1,630,368 bytes). Before the gate the
four new cases, `tools/analyse.sh` and the netns list twice in each of run N's and run N-box's settings
(`-count=2`) passed on their own.

## 7. Review round 1

Findings of the three verifiers (contract C, security S, gate G; B blocking, m minor, numbered in their order), what
was done at the cause, and the test or gate self-test case that fails without the fix. "Seen failing" means the fix
was taken out on this PC (2026-11-12, run N's context or the unit tier) and the named test failed; the fix was put
back and everything passed. As implementer of fix round 1 I also acted for the integrator on `tools/*.sh` and
`docs/DEVELOPMENT.md`; F-06a's files (`tools/hermeticcheck`, `internal/testbed/tier`, `internal/testbed/host`) were
not edited: what they need is in section 5, requests 8 to 13.

| Finding | Done | Proof (fails without the fix) |
| :--- | :--- | :--- |
| C-B1, S-B1 (child half), G-B2 (child half): the child's fail-closed checks have no test where they are called | `TestMarkerAloneNotTrusted` starts the test binary inside its bed with a bed marker and no bed (`ForgedMarkerChild`, three kinds, each with its own mount namespace so a fault cannot touch the bed's mounts) and requires exit 1 with the refusal of exactly the check under test | seen failing: `nsFindings` taken out of `runChild`, `mapFindings` taken out of `runChild`, `mapFindings` taken out of `stageOne`: each makes `TestMarkerAloneNotTrusted` fail (run N) |
| C-B2, S-B1 (parent half), G-B2 (parent half): `TestRefusesRealRoot` calls only the helper | `Run` takes the real uid through `entry`; `TestRefusesRealRoot` runs `run` (the dispatch, `runParent`, the start) on a recorder with a faked uid 0: refused with KF-0001 and the start never reached; uid 1000 reaches the start | seen failing: the refusal taken out of `runParent`, and `refuseRealRoot(1000)` in its place |
| C-B3, S-B4, G-m5: run N accepts any change of the PC | `nmb_host_check` (`tools/lib.sh`): runs N and N-arm accept only modules of the tier's link kinds and their `modules.dep` needs, and `bond0`, `bonding_masters`, `dummy0`, `ifb0`, `ifb1`; anything else (another interface, an interface or module gone) fails; run N-box accepts no change | gate self-test `hostcheck`: the copy's `nmb_host_facts` reports `interface v0` on its second call and `tools/test.sh N` fails; three direct calls (accepted, box mode, an interface gone) |
| C-B4: box mode never makes a bed | the tier's own tests (all but the ARM one) declare `tier.Feature("box")`; the gate's new step `test:N-box` runs the list with `NMB_TESTBED_ON_BOX=1`, no module loading, and `tierreport check -box` fails it when no test passed; the PC must not change | gate self-test `boxnobed` (the declarations taken out of the copy: `box mode made no bed`); this gate: 36 tests passed in box mode |
| C-B5: `ping_group_range` `0 65536` whatever is mapped | a Users bed maps exactly `n-1` subordinate ids and every node writes `0 <users-1>` (`pingGroupRange`); `TestUsersReexecGetsCapabilities` (now `Users(3)`) reads the map and the range | seen failing: with the old range `TestSecondUserPeerCred` and `TestUsersReexecGetsCapabilities` fail (the bed cannot be made); unit `TestUsersPlanFromSubordinateFiles` |
| C-B6, G-B4: no vlan, macvlan, dummy, VLAN filtering | `nl`: `VlanBody`/`AddVlan` (`IFLA_LINK`, `IFLA_VLAN_ID`), `MacvlanBody`/`AddMacvlan` (`IFLA_MACVLAN_MODE`), `BridgeBody`/`AddBridge` (`IFLA_BR_VLAN_FILTERING`), read back by `ParseLink`; builders `Dummy`, `VLAN`, `Macvlan`, `VLANBridge`, each with its module check | `TestVLANLinkCarriesItsSubnet`, `TestMacvlanAndDummyLinks`, `TestVLANFilteringBridge` (netns), `TestKindBodies`, `TestMacvlanAndBridgeBodies`, `TestKindBodiesRefused` (unit); the module check of each in `TestModuleCheckRefusesUnloadedKind` |
| S-B2: processes outlive the bed | both bed and test process are child subreapers; `Bed.close` kills and reaps every process still under the bed and fails the test with the list; the test process ends what a dead bed left (children in another user namespace) | `TestNoProcessOutlivesTheBed`: seen failing without the subreaper (the detached shell's parent is init) and without the call in `close` (the nested bed that leaves a stopped shell passes) |
| S-B3: `netns.Run`'s arguments run on the host before the bed | not closable in F-06b: Go evaluates them before `netns.Run` is entered | request 8 (F-06a's shape rule); open, blocking for the run-N isolation claim until F-06a adds it |
| S-B5, G-B3, C-m1: `extAckText` panics on 32-bit | the echoed length is compared as `int64` against the data before it is aligned | `TestExtAckEchoedLengthNear2GiB` and a new `FuzzNetlinkReply` seed: seen panicking (`slice bounds out of range [-2147483648:]`) under `qemu-arm-static` without the fix |
| S-B6, C-m3, G-m10: `NftTables` without the module check; only `Cable`'s check tested; raw `RT` | `NftTables` checks `nftables` first; `TestModuleCheckRefusesUnloadedKind` runs all ten builders that can load a module and checks nothing was made; `Node.RT` is a test hook only | seen failing: `needKind` taken out of `NftTables`, and out of `Tap` |
| G-B1: a netns test declared through a helper, a block or a variable is never run and never reported | run B is now `go test -json` through `tierreport declared`: every test whose run-time `NMB-NOT-RUN` line says `tier=netns reason=tier-not-in-run` must be in `hermeticcheck -list-tier netns` | gate self-test `netnsunlisted` (a `needNetns(t)` helper); `TestDeclaredFindsNetnsTestMissingFromList`; the source rule is request 9 |
| C-m2, G-m1, S-m9: run N-arm not wired | `tools/test.sh` builds the probes and runs step `test:N-arm` (default run; "not run" with the reason without binfmt `F` handlers); the step fails unless the test passed; the not-run table reads `testbed.tsv`, `testbed-box.tsv` and `testbed-arm.tsv` and lists a test only if it ran in none | this gate: `TestArmBinaryInHostMadeNamespace` passed in N-arm; `TestNotRunAcrossFiles` |
| C-m4: a nested role drops the ownership check; the caller's markers reach run N | a nested role's map must be one line to id 0 of its parent namespace (the bed's uid 0, which nothing outside a bed can map); `nmb_testbed_knobs` drops `NMB_TESTBED_NETNS`, `_NETNS_ROLE` (and F-06a's `NMB_TESTBED_ROLE`, `_POINTS`) from the caller | `TestChildCheckFindings` (a role marker forged in an `unshare -r` shell; seen failing without the map check); gate self-test `callerknobs` |
| C-m5: the IPv6 reject entries are not asserted | `onlyKernelIPv6Entries`: `/proc/net/ipv6_route` holds exactly two `::/0` `RTF_REJECT` entries on `lo` and `::1/128`, nothing else | `TestNoHostRouteOrPacketLeaves` |
| C-m6: the rogue DHCP datagram is a unicast | the client, without an address, sends from `0.0.0.0:68` to `255.255.255.255:67` on its link (`SO_BINDTODEVICE`); the rogue's port 67 must receive it; no ARP is possible, so the counted frames are the datagram (50 bytes) | `TestRogueDHCPTopology` (by reading: the old unicast to `192.0.2.254` never reaches a socket of the rogue) |
| C-m7: catalogue row 9 cannot fail | `wg0` and `wg1` are made in other namespaces of the bed first; the fresh node must still see `wg0` free | `TestCatalogue09LinkListFromFreshNamespace` (by reading: a node that shared the bed's namespace would see `wg0` taken) |
| C-m8: only the delay is applied to the kernel | 100 % loss (nothing crosses), 100 % duplication (6 of 3 datagrams arrive), and the whole set at once accepted by the kernel | `TestImpairLossDuplicationAndTheWholeSet`: seen failing with the loss and with the duplication field not encoded |
| C-m9: Users tests without `tier.Feature("users")` | added to the two tests that use `netns.Users` (`TestUsersNotRunWhenNewuidmapRefused` uses one user itself) | read |
| C-m10, G-m13: allowed-place granularity | F-06a's checker | request 11 |
| C-m11: the not-run ARM row lacks profile and kernel | F-06a's `tier.Report`; in this gate the ARM test passes in N-arm and its row has both | request 12 |
| C-m12: documented deviations | acknowledged; section 2 points 1, 2, 9 unchanged, point 13 added | — |
| S-m1: a failed nf_tables commit returns nil | `SendBatch` always reads the first message's sequence | `TestBatchCommitErrorOnFirstMessage` (socket pair; seen failing) |
| S-m2: `NLMSG_DONE` error, `NLM_F_DUMP_INTR`, port id, no lock, no timeout | the dump-end error and `DUMP_INTR` are errors; the socket is connected to the kernel and a message from another port id is dropped; a mutex per `Conn`. No receive timeout: the kernel answers every request with `NLM_F_ACK`, and a real-time timeout in non-test code would break the real-clock rule (5.8) | `TestDumpEndErrorAndInterrupted` (seen failing) |
| S-m3: `Node.Exec` gives programs descriptor 3 | programs get no descriptor 3 and write into a file in the bed's scratch tmpfs, so a background child cannot hold `Exec`; a role marks descriptor 3 close-on-exec | `TestNoProcessOutlivesTheBed` (its `Exec` returns at once with a stopped shell left) |
| S-m4, G-m2: `NMB_TESTBED_ARM_PROBES` from the caller | dropped by `nmb_testbed_knobs`, documented in `docs/DEVELOPMENT.md` | gate self-test `callerknobs` |
| S-m5: `ALLOW_MODULE_LOAD=1` honoured in box mode | refused together with `NMB_TESTBED_ON_BOX` | `TestAllowModuleLoadKnob` |
| S-m6, G-m6: no race detector on the namespace tier | not changed: brief 5.10 point 1 fixes run N's command; named in `docs/DEVELOPMENT.md` and in the gate's "not done" lines; both verifiers ran the tier with `-race`: no race | — |
| S-m7: `netns.Run` without `tier.Need` | F-06a's checker | request 9 |
| S-m8: counters read before the datagrams arrived | node x owns the far address and receives all five datagrams before the counters are read | `TestNoHostRouteOrPacketLeaves` |
| S-m10: confirmed fine | — | — |
| G-m3: `x/sys/unix` bypasses of hermeticcheck | F-06a's checker | request 10 |
| G-m4: self-test cases missing | added `netnsfail`, `netnsnoresult`, `listerror`, `netnswrites`, `callerknobs`, `offlinen`, `hostcheck`, `netnsunlisted`, `boxnobed` (in `tools/selftest-netns.sh`, sourced, to keep files under 500 lines); not added: "a not-run table that cannot be printed counts as a failure" needs a whole `tools/gate.sh` run in a copy, and that code is unchanged | the gate's self-test step |
| G-m7: fixed `hangLimit`, the 150 ms bound | not changed: the namespace tier runs on amd64 only, never under TCG (the scaled knob of 5.8 is the guest tier's, F-06c); the plain veth round trip is far below 1 ms, 150 times under the bound | — |
| G-m8: the bed's Pdeathsig from an unlocked thread | the bed child is started and waited for on one locked thread (`onLockedThread`) | read |
| G-m9: `nl.Conn` not safe for concurrent use | a mutex around every request and its answer | read |
| G-m11: `cloneRefused` takes execve errors as "not run" | `EACCES` removed (clone(2) does not give it); `EPERM` and `EINVAL` remain, because the fork/exec error of os/exec does not say which side failed, and both are refusals a sandbox gives | `TestCloneRefusedErrnos` |
| G-m12: `AsUser`'s bound wraps on 32-bit | compared as `int64` | read |
| G-m14: no CHANGELOG line for the tier | two lines under Added | — |

## 8. Fix round 2

Findings of the three verifiers of review round 2 (contract C, security S, gate G; B blocking, m minor, numbered in
their order), the cause, the fix, and the test or gate self-test case that failed before the fix. Started by a
fixer on 2026-11-12 and finished, after that agent was stopped, on 2026-11-13; all on this PC, run N's context
(`NMB_TESTBED_TIERS=netns`, outside the offline wrapper) unless a row says otherwise. "Planted" means the fault was
put back through `go test -overlay` (the tree untouched) and the named test was seen failing; "old code" means the
file at `3f0b82c` with the new test.

**F-06a's files changed in this round** (orchestrator's decision: F-06a is accepted and merged at `be73acc`; every
F-06a test still passes):

| File | Why | Test |
| :--- | :--- | :--- |
| `internal/testbed/clock/clock_test.go` (`TestNoRealSleep`) | G-B1: 360,000 fake ticks took 1.003 s under `qemu-arm-static` on a loaded PC against the 1 s bound; a tick every virtual minute is 6,000 ticks, and a real wait tied to the virtual time still breaks the bound | under `qemu-arm-static` on an idle PC: old 0.35, 0.37, 0.76 s; new 0.01, 0.01, 0.02 s |
| `internal/testbed/tier/report.go`, `tier_test.go` | G-B2 (a): a passed test with a subtest that ended not run counted as passed (5.7.3); request 12: a not-run row keeps the profile and kernel of the test's own `NMB-TIER` line | `TestReportSubtestNotRunAndTierFacts` fails on the old code (no subtest row, no kernel) |
| `tools/hermeticcheck/tests.go`, `rules.go`, `allowed.go`, `main.go`, `main_test.go`, test data under `testdata/mod` | S-B1, C-B3, G-B4 (S-B3 of round 1, request 8): the arguments of `netns.Run` are `t`, a function literal, `netns.Users(<integer literal>)`, `netns.Role(<string literal>, <function literal>)`, `netns.NoUnprivICMP()`, nothing else; G-B2 (a), request 9: `tier.Need` only as a test's first statement, its arguments `t`, `tier.Netns`/`tier.Unit`, `tier.Feature`/`tier.Guest` of string literals, and `netns.Run` only in the shape; request 10: `golang.org/x/sys/unix` clock, exec and getenv names, with `unix.ClockGettime` allowed by name only in `internal/testbed/netns` (new `AllowedNames`, printed by `-allowed`); S-m3: only `internal/testbed/nl`, `netns` and `armprobe` import `nl` (rule `nlimport`); request 11: the allowed-place reasons name what the netns places do | `TestFlagsNetnsArgumentsAndPlacement`, `TestFlagsUnixNamesAndNlImport`, `TestAllowedPlacesListed`; the checker of `3f0b82c` run on the new test data reports none of the 16 new findings (the verifiers' `hostView()`, an immediately called function literal, a variable function, `tier.Feature(feature())`, a helper, a subtest, the `unix` names, the `nl` imports); the new one reports all |

`internal/testbed/host` was not changed.

| Finding | Cause | Fix | Test that failed before |
| :--- | :--- | :--- | :--- |
| C-B1: nothing proves the bed calls the test's function | the parent took the child's `--- PASS` as the test's pass | `runInBed` prints `NMB-BED-RAN test=<name>` after the function returned; `reportPassed` takes a pass only with that line for this test; `relay` renames the child's line | planted `_ = fn` in `runChild`: `TestCableCarriesPing`, `TestNoHostInterfaceVisible` fail ("passed without running the test's function"); planted inside `runInBed` (line still printed): `TestRunInBedCallsTheFunction` fails; a function that fails gets no line (same test); `TestReportChildUsesTheChildsResult` cases without the line or with another test's line fail |
| C-B2, S-B3: the role marker's refusal in `runRole` has no test where it is called | `TestMarkerAloneNotTrusted` forged only the bed marker | `ForgedRoleChild` (test hook) starts the test binary in the bed with a role marker naming the bed's namespaces as the parent's, three kinds: the bed's user and network namespaces; the same with the nested flag; namespaces of its own with a map that is not the bed's. Each must exit 1 with its refusal and the role must not run (no output, no data) | planted `false &&` in `runRole`'s check: `TestMarkerAloneNotTrusted` fails ("exit 0 data \"ran\" ... the forged role ran") |
| C-B3, S-B1, G-B4: arguments of `netns.Run` run on the host | the shape rule checked only the statement count | F-06a's `hermeticcheck`, table above | table above |
| C-B4: a Users fault in run N is a green not-run | `tierreport check` counted no not-run as a finding | `-allow-notrun`: run N accepts only `knob-unset`, N-box `not-a-box-test` and `module-not-loaded`, N-arm none; any other not-run is a finding | `TestCheckRefusesNotRunReasons` fails on the old code (no flag); gate self-test `netnsnotrun` (a bed ending "not run: newuidmap-write-refused-eperm" fails run N) |
| S-B2, G-B3: processes and namespaces outlive the test on a timeout, a SIGKILL or a crash that holds the bed's stdout | subreapers die with the processes they guard; `cmd.Wait` waits for the stdout pipe | the bed is cloned with `CLONE_NEWPID` too and mounts its own `proc`: it is pid 1 of its namespace, and when it ends in any way the kernel kills everything in it, which closes the pipe. The subreapers and `endBedOrphans` are gone. The gate also sets a token `NMB_GATE_BED_RUN` for each namespace run and, afterwards, names and kills by pid every process that still carries it and fails the run (`nmb_bed_leftovers`) | `TestNothingOutlivesADeadBed`: a nested bed starts a running shell that holds its stdout and then exits without clean-up; without the PID namespace the test hangs until go test's timeout (seen, 40 s), with it the wait returns and nothing is left. Gate self-test `bedleftover` (the copy without the PID namespace leaves a `sleep`; run N fails with "processes of its beds running, now killed"). By hand, scratch test through `-overlay`: `setsid sleep 271 &` then a hang, `-timeout=12s`: the sleep ran during the test and was gone after the panic; the same with SIGKILL to the test binary (its pid read from the go test process tree) |
| S-B4: `endBedOrphans` has no test | — | removed: the PID namespace replaces it (row above) | — |
| G-B1: run E failed, `TestNoRealSleep` | F-06a's real-time bound under QEMU | table above; `cross_run` no longer stops at the first failing package (G-m8): every package is compiled and run, the failed ones are named | table above |
| G-B2 (a): `tier.Need` in a subtest hides a test from every run | `-list-tier` and `tier.Report` saw top-level declarations only | `hermeticcheck` rule `tierneed`; `tier.Report` subtest rows (table above) | table above |
| G-B2 (b): a subtest that ended not run inside a bed reads as a pass | `reportChild` looked at the top-level result only | `reportPassed`: a skipped subtest with its not-run line makes the test not run with that reason (`subtest <name>: <detail>`); one without a not-run line fails the test | `TestReportChildUsesTheChildsResult` (two new cases); gate self-test `netnssubnotrun` |
| C-m1: no test pins the cable ends' reserved MACs | — | `TestBedTakesReservedValuesOnly` | planted a kernel-random MAC on end A: fails (that end's MAC is not of `02:00:00`) |
| C-m2: `Addr`/`Route` refusals untested | — | the same test: a private address, loopback, a route to a private network, a default route via a private gateway, each refused, routes unchanged | planted `Addr` check off, and `Route` check off: each fails |
| C-m3: the reject rule's module check untested | the table had no reject rule | `TestModuleCheckRefusesUnloadedKind` row "Nft with a reject rule" with `nf_tables` loaded and `nft_reject_inet` not | planted `needKind("nft-reject")` off: fails |
| C-m4: the ownership check (`NS_GET_USERNS`) never runs against a real process | — | `ForgedMarkerChild("not-owned")`: a user and mount namespace of its own in the bed's network namespace, uid and gid 0 mapped to the bed's 0, a marker that expects that map: only the ownership is wrong | planted `netOwnedByOwnUser` returning true: `TestMarkerAloneNotTrusted` fails |
| C-m5, S-m6, G-m7: `/bin/sh` has no `system` row | — | rows for `sh` (dash 0.5.12) and `sleep` (coreutils 9.4) in `docs/DEPENDENCIES.md`; named in `hermeticcheck`'s allowed-place reason | `tools/deps.sh depcheck` passes with them |
| C-m6: `NMB_TESTBED_ARM_PROBES` not named | — | named in `hermeticcheck`'s allowed-place reason (brief section 7 is the brief; `docs/DEVELOPMENT.md` has the knob since round 1) | — |
| C-m7: `TestUsbUplinkMatchesFakesysTree` shows a name only | the join needs F-04d's detection | not changed; waits for F-04d | — |
| C-m8: N-arm stricter than F-04e 6.4, "ok" without binfmt | — | kept as a default step; a step whose WHERE says "not run" is marked `not-run` in the console and the summary, rc 0 (S-m1 too) | gate self-test `netnsarmfail` checks the failing path where the handlers exist, the label where not |
| C-m9: the not-loaded path only with fake module files | brief 5.4.7 allows it | not changed | — |
| S-m2: `nmb_host_check` ignores a failing `diff`/`sed` | process substitutions | the accepted list and the diff are read into variables; a list that cannot be made, or `diff` exit above 1, fails the check | by reading (bash) |
| S-m3: `nl` importable by any test | — | rule `nlimport` (table above) | table above |
| S-m4: a forged role marker passes the nested check in F-00's wrapper shape | — | not changed: such a process has no capability over anything outside its own namespace, `nmb_testbed_knobs` drops the variable, and since this round `runRole`'s refusals are tested where they are called | — |
| S-m5: `endProcesses` pid reuse | — | with the bed's own PID namespace the pids it reads and kills are of that namespace only, so a reused pid can only be a process of the same bed | — |
| S-m7: `/etc/subgid` matched by gid | `subordinate(subg, name, gid)` | keyed by the user's name or uid, as `newgidmap` reads it; `planUsers` lost its gid argument | `TestUsersPlanFromSubordinateFiles` new case (a `1000:` line in `/etc/subgid` for uid 1000 beside a line for 1001; the old call with gid 1001 took the wrong one) |
| S-m8, G-m5: the bed child has no `-test.timeout`; no bound on `newuidmap`/`nl` | — | not changed: a hung bed now ends with the parent's timeout and leaves nothing (row S-B2); a real-time bound in non-test bed code would break the real-clock rule | — |
| G-m1: no self-test for N-arm's check; the not-run table's failure path | — | case `netnsarmfail`; the table's failure path still needs a whole `tools/gate.sh` run in a copy (open) | — |
| G-m2: two `#nosec G115` claims not checked | — | `RouteBody` refuses a negative link, `MoveBody` a move with no descriptor and a pid of 0 or less | `TestKindBodiesRefused` (three new cases) |
| G-m3: `nmb_host_check` accepts `bonding`, `ifb`, `wireguard` | — | only the modules of the kinds the tier makes and `dummy0`; `docs/DEVELOPMENT.md` says the check sees the whole PC, so another agent's change is blamed on the run | gate self-test `hostcheck` |
| G-m4: the Pi 4 budget of 5.9 is not measured | — | not done (open); the verifier's figures by hand: 11-12 times the amd64 time including QEMU start-up | — |
| G-m6: allowed-place reason narrower than the relaxation | the checker relaxes whole rules per place | reasons updated; one rule is now relaxed by name (`unix.ClockGettime`); the abspath relaxation stays per place | — |
| G-m8: `cross_run` stops at the first failure | — | row G-B1 | — |

Also fixed in this round, found by its own runs: `TestMacvlanAndDummyLinks` failed once in about 40 runs ("mv0
received 2 packets"): the macvlan counts a broadcast it receives from its work queue after handing it on
(`macvlan_broadcast`), so the reply can come back before the ARP request is counted. It now counts the two echo
requests, which reach `mv0` only when `a` resolved the address to `mv0`'s own MAC. Isolation test changed with the
PID namespace: `TestNoHostRouteOrPacketLeaves` moved a cable end to "the parent's pid and pid 1" (EPERM); now pid 1
is the bed, the parent has no pid in the bed's namespace (`ESRCH`, and `/proc/<parent pid>` does not exist), and a
role in a user namespace nested in the bed can neither move nor set down the bed's cable end (`EPERM`, the bed's
own shape towards the host). The gate prints each namespace run's leftover-process result just before its stderr,
inside the 40 lines a failed step shows (self-test `bedleftover` missed its marker otherwise).

## 9. Narrow round (2026-11-18)

The owner approved one narrow round on 2026-11-18 after review round 3 held the package. Only its two blocking
findings were fixed, each at its cause and with a test that fails without the fix; everything else seen is listed
under "Open items" below and was not changed. All runs were on this PC, run N's context (`NMB_TESTBED_TIERS=netns`,
outside the offline wrapper), with `nice -n 10`, `GOMAXPROCS=2`, `-p 1`. "Planted" means the fix was removed,
either through `go test -overlay` (the tree untouched) or in a scratch copy of the tree, and the named test was
seen failing.

| Finding | Cause | Fix | Test | Planted fault that made the test fail |
| :--- | :--- | :--- | :--- | :--- |
| 1 (contract lens, security): `hermeticcheck`'s per-argument rule for `netns.Run` (`runArgAllowed`, `tools/hermeticcheck/tests.go`) is right, but its tests did not pin it: three of its checks could each be removed with `go test ./tools/hermeticcheck` still passing | the test data had several rejected arguments on one line (`TestArgumentsOnHost`), and the tests match findings per line, so one remaining check kept the line flagged | test data and assertions only, the checker is unchanged: `TestArgumentsOnHost` is replaced by eleven tests in `testdata/.../netnspkg/z_test.go`, one per check of `runArgAllowed`, each with exactly one rejected argument on a line of its own and all its other arguments allowed: not `t` (`hostT(t)`), not a function literal (`bedFn`), another call (`hostView()`), an immediately called function literal, `Users` of a call, `Users` with two arguments, `Role` with a called name, `Role` with a function value, `Role` with a called body, `Role` with three arguments, `NoUnprivICMP` with an argument (the three count cases do not compile; the checker reads no types, so it holds the count itself) | `TestFlagsEachRejectedNetnsArgument` (new: a `netnsshape` finding at each of the eleven lines) and `TestFindingsMatchWantComments` (each line has its `want:netnsshape`); `TestListTierNetnsAndGuest` lists the new tests | each of ten plants of `runArgAllowed` through `-overlay`, one at a time (scratch `f06b-narrow/hc`): case 0 `return true`; case 1 `return true`; `Users` without the literal check (the verifier's h3); `Users` without the count; `Role` without the name check; `Role` without the body check; `Role` `&& fn` to `\|\| fn` (h2); `Role` without the count; `NoUnprivICMP` without the count; every other call accepted (h1). Each made `go test ./tools/hermeticcheck` fail (rc 1) with exactly the line(s) of that check missing ("no netnsshape finding at ..."): one line each, two for the body check (`roleFn`, `mkRole()`), four for h2, three for h1 |
| 2 (security lens): a Users bed outlives a test process that is killed or times out | the bed's parent-death signal (`Pdeathsig: SIGKILL`, set by Go before the first `execve`) is cleared by the kernel at the Users bed's second `execve`: that `execve` grows the permitted capabilities from empty to full, and `commit_creds` sets `pdeath_signal = 0` when the new capabilities are not a subset of the old (the euid does not change: the kernel uid is the caller's in both stages). The round-2 PID namespace kills everything when the bed ends, but nothing ended a Users bed when its test process died | stage 2 of a Users bed (`runChild`, `internal/testbed/netns/child.go`), before any other stage-2 check: lock the goroutine to its thread for the bed's whole life, `prctl(PR_SET_PDEATHSIG, SIGKILL)` again (`keepParentDeath`), then check that the parent still lives: descriptor 3, the release pipe whose only write end the parent holds until the bed ends (`startUsers`), now stays open across the second `execve` (stage 1 reads it with `read(2)` and no longer closes it); a zero-timeout `poll(2)` on it must see no event, else the bed is refused with `parent-gone` (`parentHolds`); then the descriptor is closed. Chosen over another process as the PID namespace's init: the bed already is that init, and a second init (stage 1 kept as pid 1, stage 2 its child) would change every test that checks the bed is pid 1 and the parent's view of the bed. Why the check: a parent that ended before the `prctl` sends no signal (prctl(2)), and `getppid()` is 0 for a PID namespace's init (pid_namespaces(7)), so the parent's liveness is read from the pipe. Why the lock: the signal belongs to the calling thread (`current->pdeath_signal`), and Go ends a thread whose goroutine exits locked (`Node.Do` on failure, `startIn` with a time namespace); while the bed's goroutine holds its thread, no such goroutine can run on it | gate self-test case `usersbedkilled` (new, `tools/selftest-netns.sh`, in the gate's case list): a planted Users-bed test whose bed leaves a tagged shell with a `sleep` running in the background and then blocks; the test binary runs with run N's variables and a token of its own; once the tagged shell is there, the binary is killed with SIGKILL (variant `kill`) or runs into `-test.timeout=30s` (variant `timeout`, rc 2 and the timeout panic required); then no process with the token may be left after at most 10 s (`nmb_bed_leftovers`). With the fix: `kill` rc 137, `timeout` rc 2, "no process of run usersbedkilled-... outlived its test" for both (selftest ok, 49 s). Also `TestMarkerAloneNotTrusted` new kind `stage-two-parent-gone` (`ForgedMarkerChild`: a stage-2 Users marker whose descriptor 3 still holds the release byte and whose write end is closed; it must exit 1 with `netns: refused: parent-gone`), and unit test `TestParentHoldsTheReleasePipe` (a writer and nothing to read: alive; a byte to read, or the writer closed: `parent-gone`) | in scratch copies of the tree, `tools/gate-selftest.sh usersbedkilled`: (a) `keepParentDeath` without the `prctl`: rc 1, `kill`: "processes with the token then: [74129 74155 74160]" (the bed, the shell, the sleep) after 10 s; (b) the whole fix removed (`child.go`, `check.go` of `c3a0f46`): rc 1, `kill` the same, and run with the variant `timeout` first: rc 2 from the test binary, then "processes with the token then: [82121 82143 82147]; FAILED: run usersbedkilled-timeout left 1 processes of its beds running, now killed: 82121". Through `-overlay`: (c) `keepParentDeath` without `parentHolds`: `TestMarkerAloneNotTrusted` fails ("stage-two-parent-gone: exit 1, want ... parent-gone"; the child was refused by the map check instead, `unexpected-id-map`); (d) `parentHolds` never reporting: `TestParentHoldsTheReleasePipe` ("a byte to read: <nil>", "the writer gone: <nil>") and `TestMarkerAloneNotTrusted` fail. After every run no process with a token was left (`ps`) |

Sources read for finding 2 (2026-11-18): prctl(2) `PR_SET_PDEATHSIG`,
https://man7.org/linux/man-pages/man2/PR_SET_PDEATHSIG.2const.html (man-pages 6.19, 2026-02-08): sent "upon
subsequent termination of the parent thread", cleared "upon changes to any of the following thread credentials:
effective user ID, effective group ID, filesystem user ID, or filesystem group ID", none sent when the parent ended
before the call, the parent is "the thread that created this process"; pid_namespaces(7),
https://man7.org/linux/man-pages/man7/pid_namespaces.7.html (6.19, 2026-05-13): when the init ends the kernel
kills every process of the namespace with SIGKILL, and `getppid()` returns 0 for a process whose parent is outside;
credentials(7), https://man7.org/linux/man-pages/man7/credentials.7.html (6.19, 2026-07-02), and execve(2),
https://man7.org/linux/man-pages/man2/execve.2.html (6.19, 2026-02-08): neither names the capability case (execve(2)
names only set-user-ID and set-group-ID programs). The capability case is in the kernel's source:
`kernel/cred.c` `commit_creds` (https://raw.githubusercontent.com/torvalds/linux/master/kernel/cred.c, read
2026-11-18) clears `task->pdeath_signal` when euid, egid, fsuid or fsgid change "|| !cred_cap_issubset(old, new)";
`kernel/sys.c` (same place, same day): `PR_SET_PDEATHSIG` sets `me->pdeath_signal` of `current`, the calling
thread. The verifier's reading (PR_GET_PDEATHSIG 9 at stage 1, 0 at stage 2) matches.

Results of this round's own runs (before the gate): `go test ./tools/hermeticcheck` ok; `hermeticcheck -module nmb .`
"18 packages, no findings"; the netns package in run N's context, whole list: rc 0, 53 passed, 1 skipped
(`TestArmBinaryInHostMadeNamespace`, knob unset), `TestParentHoldsTheReleasePipe` being the new one; `shellcheck`
of the two self-test scripts clean.

**F-06a files changed in this round** (F-06a is merged on main; for the integrator):

| File | Why | Test |
| :--- | :--- | :--- |
| `tools/hermeticcheck/main_test.go` | finding 1: `TestFlagsEachRejectedNetnsArgument` (new); the two markers of the removed `TestArgumentsOnHost` taken out of `TestFlagsNetnsArgumentsAndPlacement`; the netns list of `TestListTierNetnsAndGuest` | itself, row 1 |
| `tools/hermeticcheck/testdata/mod/internal/sample/netnspkg/z_test.go` | finding 1: one test per check instead of `TestArgumentsOnHost` | row 1 |

Shared file (F-00's) changed: `tools/gate-selftest.sh`, the case `usersbedkilled` added to its list (its body is in
F-06b's `tools/selftest-netns.sh`). `docs/DEVELOPMENT.md`: one sentence on the re-armed parent-death signal.

Open items (seen, not changed in this round):

1. `tools/lib.sh` `nmb_bed_leftovers`: under the gate's `set -e`, `left+=("$pid ($( ... <"$p/cmdline" | cut ...))")`
   ends the function without its message when a process vanishes between the read of its environment and of its
   command line, as the processes do that the kernel kills with their PID namespace's init, which the function
   killed a moment before. Seen twice in this round's planted runs (rc 1, so the run still fails, but without the
   "FAILED: ... left" line). The verifier's minors on the same function (SIGPIPE under `pipefail` with a large
   environment, the count missing processes killed with their init, the pid-reuse window) stay open too.
2. The thread lock of stage 2 (`runtime.LockOSThread` around the bed's life) has no test that fails without it: a
   fault needs a goroutine that ends locked on the thread that set the signal, which no test can arrange on
   purpose. It is argued above, not proved.
3. No go test of runs N or N-box reads the bed's parent-death signal itself (`PR_GET_PDEATHSIG` writes through a
   pointer, which needs `unsafe`, used nowhere in the repository). The kill and timeout proof is the gate self-test
   `usersbedkilled`, which runs on the PC only; P-02's box mode has no proof of its own, and no backstop like
   `nmb_bed_leftovers`.
4. `usersbedkilled` covers the Users bed only; the one-user bed's kill and timeout path (its signal is set by Go
   before its only `execve` and kept) is shown by the verifiers' hand runs, by no case of its own.
5. The other minors of review round 3 are unchanged: contract 1-3 (the nested mover's `EPERM` reason, notes
   section 2 point 13 against brief 5.4.1 points 1 and 3, `runChild -> runInBed` pinned only by the self-test
   `netnsfail`), security 3-5 (a fresh proc mount refused under locked overmounts, the user bus reachable from a
   bed, the ENOENT/ESRCH deviation recorded only in section 8).

**Gate result of the narrow round.** `NMB_GATE_JOBS=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh`, its own exit code
read, other agents' builds on the PC at the same time:

- At `e83b409` (2026-11-18 15:25 UTC): exit 1, two of 88 entries non-zero: `scan:tree` and its script entry.
  `privscan` read `token="selftest-usersbedkilled-..."` in the new case as a key (`tools/selftest-netns.sh:151`).
  Fixed in `2320c7c` (the variable is now `runid`); `tools/scan.sh tree` then ok. The new case itself was ok.
- At `2320c7c` (17:55 UTC, tree clean, run folder `build/gate/20261118T175511Z-gate-244187`): **exit 0, all 88
  entries of `summary.tsv` rc 0** ("gate: exit 0 (0 failed entries)"). `hermeticcheck` "18 packages, no
  findings"; clock jump check 1 jump in 30 s (a warning, not a failure).

What ran where (at `2320c7c`):

- **PC amd64, run N-box** (box mode, no module loading): 38 tests passed in beds of their own, the ARM test "not
  run: not-a-box-test"; the PC unchanged; "no process of run N-box outlived its test".
- **PC amd64, run N**: 38 passed, the ARM test "not run: knob-unset"; the PC kept its interfaces and modules; no
  process outlived its test. **Run N-arm** (amd64 bed, arm64 and arm v7 probes under QEMU user mode): the ARM test
  passed. "Not run: none" over the three files.
- **PC amd64 offline**: runs A and B; run B "39 tests declared the netns tier at run time; 0 are not in run N's list".
- **QEMU user mode**: runs C and D (arm64), E and F (arm v7), all ok. **Compile only**: run G (mips, mipsle). Cross
  builds of all five targets ok.
- **Gate self-test**: every case ok, the new `usersbedkilled` included (123 s): "kill: test process rc 137 ...
  no process of run usersbedkilled-kill outlived its test", "timeout: test process rc 2 ... no process of run
  usersbedkilled-timeout outlived its test".
- **Never ran**: run Q and every QEMU system guest (F-06c), `TestNetnsBoxModeInGuest` (F-06c), the history scan
  (only before a push), the namespace tier under the race detector, anything on the measuring box.
