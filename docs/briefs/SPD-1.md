# Brief SPD-1: the router speed foundation (sandbox, settings, outbound, results)

Package SPD-1, queued by the orchestrator on 2026-11-23 from the readiness analysis "speed-test packages on the
router" (topic `core`, section 5 "Recommendation", items 1-4). Written by the implementer (skill
`nmb-native-implement`) on `pkg/SPD-1` from int/2 `72a92d7`, before the code. It is the smallest set of core
pieces with which a speed engine (the analysis names iPerf3, M-09, as the first: no TLS, no outside program,
an IP literal needs no DNS) can run end to end inside the router `nmbd` (TP-Link TL-WR1043ND v1, OpenWrt
22.03.7, kernel 5.10.221, mips soft float, GOMAXPROCS 1, 5 MiB soft memory limit, 9 MiB data limit, user `nmb`
372 under ujail, nmbd's own seccomp filter). No engine, runner or budget logic is part of it (items 5-8 of the
analysis).

## 1. Facts read

| Fact | Source |
| :--- | :--- |
| The router filter allows `socket` for AF_UNIX only (`exactRule`), and has no `setsockopt`, `sendto`, `recvfrom`, `recvmsg` | `internal/sandbox/seccomp_linux_mips.go`, `allow_linux_mips.txt`, `consts_linux_mips_test.go` `neverAllowed` |
| M-01 (uncommitted, `~/nmb-work/wt/M-01-impl`) adds a rule of alternatives (`altRule`, `argCond`, `equal`, `appendAlt`) to `bpf.go`, a `socketRule` (AF_UNIX, or AF_INET/SOCK_DGRAM/IPPROTO_ICMP) and a `sockoptRule` (SOL_SOCKET SO_TIMESTAMPNS_NEW/OLD, SO_RCVBUF), and `sendto`, `recvmsg`, `setsockopt` to the allow list | `git diff` of that worktree, 2026-11-23 |
| Go 1.27.4 `net` sets on every socket it makes: `IPV6_V6ONLY` (IPPROTO_IPV6) on AF_INET6, error ignored; `SO_BROADCAST` on every datagram socket, **error returned** (a UDP dial fails without it); on a TCP connection `TCP_NODELAY` and, with keep-alive on (the default), `SO_KEEPALIVE`, `TCP_KEEPIDLE`, `TCP_KEEPINTVL`, `TCP_KEEPCNT`; `SetReadBuffer`/`SetWriteBuffer` are `SO_RCVBUF`/`SO_SNDBUF`. Its IPv6 probe makes `socket(AF_INET6, SOCK_STREAM, IPPROTO_TCP)`, its dials `socket(family, type, 0)`, always with `SOCK_NONBLOCK|SOCK_CLOEXEC` | GOROOT `src/net/sockopt_linux.go`, `ipsock_posix.go` 25-80, `tcpsockopt_unix.go`, `tcpsockopt_posix.go`, `sockopt_posix.go`, `sock_cloexec.go` |
| `UDPConn.WriteTo` is `sendto`, `ReadFrom` is `recvfrom`, `ReadMsgUDP` is `recvmsg`; a connected socket's `Read`/`Write` are `read`/`write` (allowed); the resolver's exchange uses a connected socket | GOROOT `src/net/fd_unix.go`, `internal/poll/fd_unix.go`, `dnsclient_unix.go` |
| On mips `SOCK_DGRAM` is 1 and `SOCK_STREAM` 2 (swapped against every other arch) | `syscall` `zerrors_linux_mips.go`; pinned in the test |
| Kernel 5.10.221 `sock_bindtoindex_locked`: `if (sk->sk_bound_dev_if && !ns_capable(net->user_ns, CAP_NET_RAW)) return -EPERM` | `net/core/sock.c` at v5.10.221 (read 2026-11-23) |
| The run root `/tmp/nmb` is a tmpfs of its own, `size=64k,nr_inodes=32`; procd gives nmbd `fsize=16384`: every file nmbd writes, also on the USB stick, stops at 16 KiB, and a write past it raises SIGXFSZ, whose default action ends the process | `tools/router/files/etc/init.d/nmbd`; RT-1043b4 |
| The data stick is mounted (vfat, `uid=372,gid=372,umask=0077`) at `/mnt/nmb-data`; the worker makes `/mnt/nmb-data/nmb`, uid 372, 0700; the mount point itself is a root-owned 0755 folder on the overlay when nothing is mounted | `tools/router/image-files/usr/libexec/nmb-data-worker` |
| The router profile has no settings file reader; F-04a puts the file at `/etc/nmb/nmb.conf` (RT-1043 4.2) and gives the dialect (3.2), the types (3.3), the bad-value rules (3.4) and the keys (3.5.8, 3.5.9, 3.5.23); `internal/config/schema` has every key's type, limits, default and alternatives | `docs/briefs/F-04a.md`, `spec/config/keys.json` |
| The speed test row has the columns of F-04b 3.5.5 (`id` .. `user_agent_custom`), codes of 3.4 (`trigger`, `status`, `engine`), unknown is NULL never 0 (3.3 point 2), text limits and control-character rule (3.3 point 6), ids never reused (3.3 point 7) | `docs/briefs/F-04b.md` on `pkg/F-04` (the file is not on main or int/2) |
| C-01 (brief accepted, no code) names the tolerant reader, the `missing` and `unreadable` states and the opener register `spec/files/openers.json` | `docs/briefs/C-01.md` on `pkg/C-01`, 3.1, 5.1 |
| `nmbd` links `net`, `net/netip` and `dnsmessage` already; headroom to the size budget is 589,633 B stripped and 193,348 B xz; `config/schema` costs about +37 KB xz, a TCP/UDP dial about +70 KB xz | readiness analysis, section 4 |

## 2. Requirements

| Id | Requirement |
| :--- | :--- |
| SPD1-R1 | The router filter allows `socket` for AF_UNIX in any form (as before), the ICMP echo socket of M-01 when merged, and in addition exactly: AF_INET and AF_INET6 with `SOCK_STREAM` and protocol 0 or IPPROTO_TCP, and with `SOCK_DGRAM` and protocol 0; the type may carry only `SOCK_NONBLOCK` and `SOCK_CLOEXEC` beside it. Raw, packet, netlink and every other domain, type or protocol stay EPERM. |
| SPD1-R2 | `setsockopt` is allowed only as: SOL_SOCKET with `SO_BINDTODEVICE`, `SO_RCVBUF`, `SO_SNDBUF`, `SO_BROADCAST`, `SO_KEEPALIVE`; IPPROTO_TCP with `TCP_NODELAY`, `TCP_KEEPIDLE`, `TCP_KEEPINTVL`, `TCP_KEEPCNT`; IPPROTO_IPV6 with `IPV6_V6ONLY`. Every other level or option (`SO_RCVBUFFORCE`, `SO_MARK`, `SO_PRIORITY`, `SO_ATTACH_FILTER`, `SO_REUSEADDR`, `IP_TOS`, `IP_HDRINCL`, ...) stays EPERM. |
| SPD1-R3 | `sendto`, `recvfrom` and `recvmsg` are allowed (and `fstatfs64` for R15); `sendmsg`, `sendmmsg`, `recvmmsg`, `shutdown`, `socketpair`, `accept` stay refused. **Residual risk (round 2, F4):** `bind`, `listen` and `accept4` stay unruled (allowed for the control socket; their address is a pointer the filter cannot read), so with inet sockets allowed nmbd could be made to listen on the network. Mitigations: Go's `Listen` sets `SO_REUSEADDR`, which is refused; nmbd holds no capability (CAP_NET_RAW removed from its capabilities file); fw4's nmbd include; the status member `listening_sockets` (nmbd's own listening sockets from `/proc/self/net`, at start and every minute). N-02 owns the firewall beyond that. |
| SPD1-R4 | The allow list, the generated `zallow_linux_mips.go`, the trace (a new traced run `jailprobe --once --net` that makes those calls through NET-min on loopback) and `seccompgen check/justify/linked` agree; the new names sit in their own commented block. |
| SPD1-R5 | CFG-min reads, read only, the keys of `[iperf]` (all but `schedule_cron`), `[speedtest]` `iperf3_interval_min`, `ookla_interval_min`, `cloudflare_interval_min`, `fastcom_interval_min`, `rtr_interval_min`, `daily_data_limit_mb`, and every key of `[data_cap]`, each typed by its `internal/config/schema` row (type, limits, allowed words, alternatives, default). It never writes, creates or locks anything. |
| SPD1-R6 | The dialect of F-04a 3.2 for these sections: comments, headers (case sensitive, trailing text warned), first `=` or `:`, keys lowered, values trimmed, a continued value is `multiline` (default used), duplicate section joins, duplicate key last wins, BOM and CR removed, a line with invalid UTF-8 or over 64 KiB ignored, `[DEFAULT]` not special. |
| SPD1-R7 | An invalid value gives the key's default and one issue `{section, key, line, code}`, never the value; out-of-range numbers are never clamped; `iperf.extra_servers` (unknown items dropped) keeps its first 8 valid items and gives one `item_dropped` issue for the rest (round 3, N3); `nan`/`inf`, `1_000`, non-ASCII digits are refused. A missing file (or folder) gives every default and the state `missing`; an unreadable one (symlink, not regular, more than one link, owner other than root, writable by group or others, over 1 MiB, I/O error) the defaults with the `failsafe` overrides and the state `unreadable`. |
| SPD1-R8 | NET-min `Dial` and `DialUDP` take a context, a network of `tcp`/`tcp4`/`tcp6` or `udp`/`udp4`/`udp6` and an `addr:port` literal; with a pinned link the socket is bound with `SO_BINDTODEVICE` to it before `connect`, without one it is not bound. The link name follows the `ifname` grammar of F-04a 3.3; zoned addresses, names and port 0 are refused (no implicit lookup, no `net.Interfaces`, which would need a netlink socket). |
| SPD1-R9 | The default-route link is read from `/proc/net/route` (destination and mask 0, flags RTF_UP, lowest metric, then first line) and `/proc/net/ipv6_route` (`::/0`, RTF_UP, not RTF_REJECT, not `lo`, lowest metric); a file without such a route gives "no route", never a guessed link. |
| SPD1-R10 | Interface byte counters are read from `/sys/class/net/<link>/statistics/rx_bytes` and `tx_bytes` as `uint64`; a missing or bad file is an error, never 0. |
| SPD1-R11 | The resolver takes the `nameserver` lines of `/etc/resolv.conf` (at most 3, IP literals, as Go reads them), uses them through the same bound dialer, and fails closed when the file has none (no fallback to `127.0.0.1:53` or `[::1]:53`, which Go's own reader uses). |
| SPD1-R12 | One unprivileged `SO_BINDTODEVICE` on a fresh socket works on 5.10 without CAP_NET_RAW (1); NET-min binds each socket once and never re-binds, so it never needs the capability. |
| SPD1-R13 | A result row is one JSON object per line whose member names are the column names of F-04b 3.5.5 and nothing else; an unknown value is an absent member (NULL), never 0 or a placeholder; `trigger`, `status`, `engine` are codes of F-04b 3.4; text members are cut at a rune boundary to the column limit with control characters other than TAB and LF replaced in `error`; `raw_json` must be one JSON object; a line is at most 4 KiB. |
| SPD1-R14 | Rows are kept in a ring bounded by bytes. Without the stick only in process memory (24 KiB of lines; lost when nmbd stops, `results_lost_at_restart: true`): **no file in the run folder's 64 KiB tmpfs** (round 2, F2). On the stick 64 slots of 16 KiB (1 MiB); no file passes 16 KiB (fsize); a full slot is followed by the next, emptied first, and the next becomes active only once the row is written there (round 2, F1). A torn or bad line is skipped and counted, never fatal. |
| SPD1-R15 | While the stick is mounted every row is also appended there; when it comes later, the rows in memory it lacks (by id) are copied. Mounted means: `/mnt` (root's), then `nmb-data` and `nmb` below it, each opened with O_NOFOLLOW through the one before, `nmb` of uid 372 mode 0700, on another device than `/mnt` and on vfat (`fstatfs`, MSDOS_SUPER_MAGIC); it is looked at again before each write to the stick (round 2, F6); otherwise nothing is written there (never the flash). |
| SPD1-R16 | Ids are never reused: the store keeps the next id (it only grows; round 2, F1), raised to the stick's highest id plus one when the stick comes; rows in memory whose ids the stick already uses get new ids. |
| SPD1-R17 | Usage counters (bytes moved by speed tests, per UTC day and per `[data_cap]` period, in total and per link; link names checked) are one statefile JSON `usage.json` on the stick when mounted; else in process memory only, reset at a boot or restart, with `usage_reset_at_boot: true` in the status record. Never written to flash or to the run tmpfs. When the stick comes, the memory counters are added to the stick's file (same periods). The windows only move forward (round 2, F3): a wall clock stepped back keeps the current day and period. Exception (round 3, N2): a stored window that starts more than a day after now (a wrong step forward, then back) is moved back to the window that holds now, its counts added into it (never lost). |
| SPD1-R18 | The IPC verb `speed.results` (callers: the root component only) answers `{rows, more, store, usage}` for `{after_id, limit}` (limit 1-50, default 50), oldest first. |
| SPD1-R19 | `nmbd --results` (router build, as root, behind the seccomp proof as `--status`) prints every kept row as one JSON line, every non-ASCII character escaped, then exits 0; 1 when the daemon cannot be asked. `docs/cli/nmbd.md` documents it and the row format. |
| SPD1-R20 | No `crypto/rand` (memory.sh), no `net/http`; the router binary stays inside the build.sh budgets with at least 200 KB stripped headroom (round 2, F5: speedconf links a generated subset of the key table, not the whole table); the size delta is measured and recorded in `docs/briefs/SPD-1-notes.md`. |

## 3. Trace to the readiness analysis and the briefs

| Analysis item (core, section 5) | Here | Briefs |
| :--- | :--- | :--- |
| 1 SBX-net | R1-R4, R12 | RT-1043a3 5.3 (trace and drift), RT-1043b 5.4 (ruled calls); M-01 (shared rules, merge note in 5) |
| 2 CFG-min | R5-R7 | F-04a 3.1-3.5; C-01 3.1, 5.1 (a subset of `internal/config/ini` + `value`); `spec/files/openers.json` |
| 3 NET-min | R8-R12 | F-04d 4.1.7 (Dial, Counters; subset), N-01 stand-in; F-04a 3.3 `ifname` |
| 4 STORE-min | R13-R19 | F-04b 3.3, 3.4, 3.5.5 (`speedtest`), 3.7 `id_hw` idea; C-02 stand-in; M-05 counters (stand-in, no Admit); F-04c 3.10 (verb shape); RT-1043b 3.5 (status client) |
| owner decision (usage persistence) | R17 | this package's order, 2026-11-23 |

## 4. Decisions

- **D1 setsockopt beyond the order's list.** The order named SO_BINDTODEVICE, SO_RCVBUF, SO_SNDBUF and "the
  IPPROTO_TCP options Go's net package sets". `SO_BROADCAST` is added because Go returns its error on every
  datagram socket (no UDP dial works without it); `SO_KEEPALIVE` is SOL_SOCKET but is the switch of the TCP
  keep-alive Go sets on every TCP connection; `IPV6_V6ONLY` is set by Go on every AF_INET6 socket (its error
  is ignored, so refusing it would only change the dual-stack behaviour silently). Nothing else.
- **D2 the rule mechanism.** The `altRule` of M-01's uncommitted `bpf.go` is taken over word for word (the
  same text, the same test `TestAltRule`), so the two branches add the same lines there and git merges them
  without a conflict. The alternatives of this package are separate functions (`netSocketAlts`,
  `netSockoptAlts`, file `seccomp_net_linux_mips.go`); `seccomp_linux_mips.go` only joins them.
- **D3 one probe, one trace.** The trace evidence of R3 comes from `jailprobe --once --net` (a test helper,
  never packaged), which dials TCP and UDP on loopback through NET-min with the link pinned to `lo` and sends
  and receives one datagram with `WriteTo`/`ReadFrom`/`ReadMsgUDP`. nmbd itself links no part of NET-min yet.
- **D4 strict, read-only settings.** "Strict" is the typing: every value is checked against its schema row
  and replaced by its default when it fails; the file syntax stays tolerant (F-04a 3.2.5). The file must
  belong to root and not be writable by others (edits are by SSH as root); no lock is taken (no writer).
  The daemon reads it once at start and shows `speed_config` (`ok`, `missing`, `unreadable`) and
  `speed_config_issues` in its status; nothing else uses it yet. Round 2 (F5, F7): the key rows are a
  generated subset (`keys_gen.go`, written by `internal/config/speedconf/gen` from the schema, checked by a
  test), and the file is read as a stream (one 64 KiB line buffer).
- **D5 rows without a format member.** The line holds only column names, so an import is a mapping of members
  to columns. The format is named by the file name (`results.NN.jsonl`) and this brief.
- **D6 slots, not renames (the stick only).** A ring is a fixed set of slot files `results.00.jsonl`..; the slot with the
  highest last id is the newest; on rotation the next slot is removed and started afresh. No rename and no
  listing of the folder is needed.
- **D7 mount check by device and file system.** (Round 2: three folders by O_NOFOLLOW, fstatfs vfat,
  rechecked before each write. Round 3, N1: a Mount without FSType refuses every folder; only tests and
  the trace helper skip the check, with the named `FSTypeUnchecked`, which cmd/nmbd's test refuses.) Mounted is "the stick folder opens with its rule and its device differs from
  that of `/mnt`" (the parent of the mount point, on the overlay); the worker's `storage.present` is not read.
  It is checked at start, every minute and before each write to the stick.
- **D8 usage periods.** The day is the UTC day (the router runs in UTC). The cap period is `[data_cap]
  period` (`day`, or `month` from `reset_day` 00:00 UTC). A wall clock before 2020 (not yet set after boot) is
  counted into no period: the bytes go to `unsynced_bytes` and are named in the status, never into a 1970 day.
- **D10 no capability (round 2, F4, coordinator).** `tools/router/files/etc/capabilities/nmbd.json` holds
  all five sets empty: nothing in nmbd needs CAP_NET_RAW (M-01's echo socket is datagram ICMP; a first
  SO_BINDTODEVICE needs none on 5.10). Briefs RT-1043, RT-1043a3 (A3-R03) and RT-1043b still say
  "CAP_NET_RAW only"; their owners update them.
- **D9 the verb's callers.** Rows hold personal values (`server_host`, `client_ip`), so only the root
  component (`priv`, the owner's ssh session) may read them; `status.get` stays open to every component.

## 5. Merge with M-01

The lines that may conflict when `pkg/M-01-impl` and `pkg/SPD-1` meet:

- `internal/sandbox/bpf.go`, `bpf_test.go`: the same text on both sides (D2); a conflict appears only if M-01
  changes its text before it commits.
- `internal/sandbox/seccomp_linux_mips.go`: the `const` block (both add `socketTypeArg`, `socketProtoArg`,
  `sockoptLevelArg`, `sockoptNameArg`, `socketTypeFlags`), the doc comment of `filterSpec`, its `rules` list
  (both remove the AF_UNIX `exactRule`) and `alts`, and `socketRule`/`sockoptRule`: the merged rule is the union
  of both alternative lists (M-01's ICMP socket and its three options; this package's `netSocketAlts()` and
  `netSockoptAlts()`; SO_RCVBUF is in both and must be listed once).
- `internal/sandbox/allow_linux_mips.txt`: both add `recvmsg`, `sendto`, `setsockopt` to the names and a comment
  block; this package adds `recvfrom` too. Keep both comment blocks, the names once each.
- `internal/sandbox/zallow_linux_mips.go`: regenerate (`go generate ./internal/sandbox`).
- `internal/sandbox/consts_linux_mips_test.go`: `neverAllowed` (both remove the message calls; this package
  removes `recvfrom` too), the reviewed lists (`probeCalls` of M-01, `netCalls` here), `ruledCalls` (both add
  `setsockopt`) and M-01's `TestMipsEchoSocketRules`, whose refused cases `{inet, dgram, 0}`, `{inet, stream,
  6}`, `SO_BINDTODEVICE` and `SO_SNDBUF` are allowed after the merge and must leave that test.

## 6. Tests

One test per requirement (named in the package's report); fuzz tests for each parser (settings dialect,
`by_type`, route files, counters, resolv.conf, result line); hermetic: loopback sockets only, every machine path
passed in (temporary folders in the tests), the fake clock of `internal/clock`. The mips tests run under
`qemu-mips-static`.

## 7. Not in this package

The engine, the runner, M-05's admission and decision logic, the cron parser, netlink and hot-plug of links,
saving settings, a per-link resolver configuration, the iPerf3 server, the ping_group_range sysctl (M-01's).

## 8. Sources

(1) Linux v5.10.221 `net/core/sock.c`, `sock_bindtoindex_locked`; `man 7 socket` (SO_BINDTODEVICE). Go
go1.27.4 `src/net`. F-04a, F-04b (pkg/F-04), C-01 (pkg/C-01), RT-1043b, RT-1043b4, M-01 worktree.
