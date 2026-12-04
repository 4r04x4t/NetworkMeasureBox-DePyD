# nmbd

The native NetworkMeasureBox program. It prints its usage and its build information; the router build
(TP-Link TL-WR1043ND v1, packages RT-1043b1 and RT-1043b2) also has the router daemon, `--daemon`, and the
command that asks it for its status, `--status`, and (package SPD-1) the command that prints its speed test
rows, `--results`, and (package M-04a) the commands that ask it for a speed test, `--speedtest`, and stop
one, `--speedtest-cancel`, and (package S-01r) the commands that set and remove the password of its
read-only web page, `--web-password` (from standard input only) and `--web-password-clear`; the daemon pings and writes minute summaries (package M-01), and records the
outages of the line, which `--outages` prints (package M-02a). The full build (PC, Raspberry Pi, arm v7;
package P-10a) has the same daemon and commands on its own places, behind its own seccomp filter for
amd64, arm64 and arm (package P-10a-1): see "The full build" below.
**QEMU only, not run on the router:** the daemon and the status
command have run in tests on the PC and under QEMU user mode (linux/mips, big-endian), where the seccomp filter
cannot be installed; they have not run under their filter on any mips kernel, in a guest or on a device.

## Usage

The block below is the exact output of `nmbd --help`. The test `TestHelpMatchesReference` in `cmd/nmbd`
compares the two byte for byte, so this entry and the program cannot disagree.

<!-- nmbd-help-begin -->
```text
Usage: nmbd --help | --version | --daemon | --status [--json] | --results
            | --outages | --speedtest | --speedtest-cancel | --web-password
            | --web-password-clear | --donate

nmbd is the native NetworkMeasureBox program. --help and --version change
nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --donate     print the project's donation addresses (Solana, Bitcoin,
               EVM) and exit. It changes nothing, needs no root and takes
               no other option.
  --daemon     router build only: run as the router daemon (started by the
               init script, not by hand). It pings its targets every 500 ms
               and writes minute summaries. It writes log lines to standard
               output, its run markers, minute file and control socket below
               the run folder, and minute files on the USB data stick when
               it is mounted; it refuses to start without its seccomp
               filter. It records an outage when every target is lost for
               15 seconds. Its read-only web page (TCP port 8080) is off
               until a password is set with --web-password and [web]
               enabled = true is in nmb.conf. It takes no other option.
  --status     router build only, as root: ask the running daemon for its
               status record and print it, one "key: value" line each. It
               writes nothing else and refuses to run without the seccomp
               filter. It takes no other option but --json.
  --json       with --status: print the answer as one JSON object
  --results    router build only, as root: ask the running daemon for its
               speed test rows and print each as one JSON line, oldest
               first. It writes nothing else, refuses to run without the
               seccomp filter and takes no other option.
  --outages    router build only, as root: ask the running daemon for the
               outages of the line it recorded and print each as one JSON
               line, oldest first, the open one last. It writes nothing
               else, refuses to run without the seccomp filter and takes
               no other option.
  --speedtest  router build only, as root: ask the running daemon for a
               speed test against the iPerf3 servers of its settings, wait
               for its end and print each of its rows as one JSON line. It
               refuses to run without the seccomp filter and takes no
               other option.
  --speedtest-cancel
               router build only, as root: ask the running daemon to stop
               its running and waiting speed tests and print its answer as
               one JSON line. It takes no other option.
  --web-password
               router build only, as root: read the password of the web
               page from standard input (one line, 10 to 128 bytes; never
               an argument, never a terminal: pipe it, for example
               read -rs P && printf '%s\n' "$P" | nmbd --web-password),
               store it as a slow hash in /etc/nmb/web-login (root:nmb,
               0640) and print "web-login: set". Every open session of
               the page ends. It takes no other option.
  --web-password-clear
               router build only, as root: remove /etc/nmb/web-login; the
               page's sessions end and its port stays closed from the next
               start. It takes no other option.

Exit status: 0 for --help, --version, --donate, a daemon stopped by SIGTERM,
SIGINT or SIGQUIT, --status when the daemon answered with a fresh record
in the state ok, --results and --outages when every row was printed
(also none), --speedtest when every row of the test is ok,
--speedtest-cancel when the daemon answered, and --web-password and
--web-password-clear when the file was written or removed; 2 for any
other use; 1 when the output cannot be written, the build information is
missing, the daemon cannot start (no seccomp filter, run folder refused,
another instance running), --status found no daemon, a record that is
not fresh, or a state other than ok, --results or --outages could not
ask the daemon or got a bad answer, or --speedtest was refused, could
not ask the daemon or had a row that is not ok, or --web-password was
refused (its reason code on stderr); 70 after a panic.
```
<!-- nmbd-help-end -->

The full build (PC amd64, Raspberry Pi arm64, arm v7; package P-10a) prints this text instead; the same
test compares it in that build:

<!-- nmbd-help-full-begin -->
```text
Usage: nmbd --help | --version | --daemon | --status [--json] | --results
            | --outages | --speedtest | --speedtest-cancel
            | --speedtest-direct | --web-password | --web-password-clear
            | --rtr-accept | --rtr-withdraw | --config-list [section]
            | --config-get key | --config-set key=value
            | --ookla-accept | --ookla-install | --ookla-withdraw
            | --import-python FILE | --verify-report FILE [SIG]
            | --update-check | --update-apply [--yes] | --tailscale-key-login
            | --mode MODE [--lan IF --wan IF [--dmz IF]] | --mode-confirm ID
            | --wifi scan|connect|disconnect|status | --donate

nmbd is the native NetworkMeasureBox program. --help and --version change
nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --donate     print the project's donation addresses (Solana, Bitcoin,
               EVM) and exit. It changes nothing, needs no root and takes
               no other option.
  --daemon     run as the measuring daemon (started by nmbd.service as user
               nmbd, not by hand). It pings its targets every 500 ms and
               writes minute summaries, and records an outage when every
               target is lost for 15 seconds. It writes log lines to
               standard output, its run markers, minute file and control
               socket below /run/nmbd, and minute files, outages and speed
               test rows below /var/lib/nmbd. Its read-only web page (TCP
               port 8080) is off until a password is set with
               --web-password and [web] enabled = true is in nmb.conf. It
               refuses to start without its seccomp filter: where the
               kernel cannot install it, --daemon and every command below
               print one line on stderr and exit with 1. It takes no other
               option.
  --status     ask the running daemon for its status record and print it,
               one "key: value" line each (as root or as user nmbd). It
               writes nothing else and takes no other option but --json.
               Root's commands find the daemon's user as --web-password
               does.
  --json       with --status: print the answer as one JSON object
  --results    as root: ask the running daemon for its speed test rows and
               print each as one JSON line, oldest first. It takes no other
               option.
  --outages    as root: ask the running daemon for the outages of the line
               it recorded and print each as one JSON line, oldest first,
               the open one last. It takes no other option.
  --speedtest  as root: ask the running daemon for a speed test against the
               iPerf3 servers of its settings, wait for its end and print
               each of its rows as one JSON line. The daemon's data cap and
               its rule of one test at a time apply, and the rows are
               stored. It takes no other option.
  --speedtest-cancel
               as root: ask the running daemon to stop its running and
               waiting speed tests and print its answer as one JSON line.
               It takes no other option.
  --speedtest-direct
               for diagnosis: run one LibreSpeed test now, in the
               foreground and without the daemon, and print one JSON line
               per engine. Nothing is stored and the daemon's data cap does
               not count it. It runs under the seccomp filter like every
               other command. It takes no other option.
  --web-password
               as root: read the password of the web page from standard
               input (one line, 10 to 128 bytes; never an argument, never
               a terminal: pipe it, for example
               read -rs P && printf '%s\n' "$P" | nmbd --web-password),
               store it as a slow hash in /etc/nmb/web-login (root, the
               group of user nmbd, 0640) and print "web-login: set". Every
               open session of the page ends. It is refused, with a reason
               code, unless /etc/passwd has the user nmbd and /var/lib/nmbd
               is that user's folder with mode 0700. It takes no other
               option.
  --web-password-clear
               as root: remove /etc/nmb/web-login; the page's sessions end
               and its port stays closed from the next start. It takes no
               other option.
  --rtr-accept as root: accept RTR-NetTest's terms for this box. It reads the
               current terms version and link from RTR's control service
               (no client ID is sent or made), prints them with "rtr-consent:
               accepted ..." and stores the acceptance in /var/lib/nmbd. From
               then on every completed RTR test is sent to RTR and becomes
               RTR open data (CC BY 4.0); RTR keeps the IP address up to six
               months. The daemon takes it at its next RTR test, without a
               restart. It takes no other option.
  --rtr-withdraw
               as root: withdraw the acceptance; the RTR client ID and loop
               series are deleted, the stored rows stay. It takes no other
               option.
  --ookla-accept
               as root: accept Ookla's End User License Agreement, Terms of
               Use and Privacy Policy for this box (personal, non-commercial
               use by its owner; one computer, not a router; Ookla keeps every
               result with the IP address). It prints NMB's summary and the
               links and stores the acceptance for the pinned program version
               in /var/lib/nmbd. It takes no other option.
  --ookla-install
               as root, after --ookla-accept: download Ookla's pinned
               Speedtest CLI archive for this machine from install.speedtest.net
               (verified TLS, size bound, SHA-256 pin), and install the program
               root-owned and read-only. A refusal by Ookla pauses every Ookla
               request (Retry-After, or 30 min doubling to 4 h). It takes no
               other option.
  --ookla-withdraw
               as root: withdraw the acceptance; the program and its home are
               deleted, the stored rows stay. It takes no other option.
  --import-python FILE
               as root, with the service stopped: import the measurements of
               a Python NMB database file (minutes, outages, speed tests)
               into the history database once. The file is only read. Only
               rows older than the box's first native minute are taken; a
               second import is refused, and an import that stopped can be
               run again. It prints the counts and takes no other option.
  --update-check
               as root: ask the daemon to fetch and verify the signed release
               manifest (GitHub Releases) and print one JSON line: available
               or up to date, the release and the installed commit. Nothing
               is fetched without this command or the web page's button.
               Until the release key is in the build every check answers
               "no release key".
  --tailscale-key-login
               as root (nmb-tailscale-key.service): log Tailscale in once with
               the auth key in /etc/nmb/tailscale-authkey (or on the boot
               partition as nmb-tailscale-authkey), then overwrite and remove
               the file. The key is never printed. Without a file it does
               nothing.
  --update-apply [--yes]
               as root: check, ask (unless --yes), then let the daemon fetch
               and verify the binary and stage it; nmb-update.service (root)
               installs it, keeps /usr/bin/nmbd.previous and rolls back when
               nmbd is not healthy within 90 s.
  --config-list [section]
               as root: print every setting of the box (or those of one
               section): its description, type, allowed values or range,
               default, when it takes effect, whether this build can
               change it here, reads it from root's file only or does not use
               it, and its current value. A secret is printed only as set
               or not set.
  --config-get key
               as root: the same for one key (its settings file name, for
               example iperf.target_port, or its web API name).
  --config-set key=value
               as root: check the value as the web page does and write it
               to the web page's settings file in /var/lib/nmbd (user
               nmbd, 0600), which the daemon reads at its next speed test.
               Only the keys the list shows as settable here are taken;
               every other key is refused (root sets it in the settings
               file). The value is never printed. [web] actions there must
               allow settings outside the file.
  --mode standalone|router [--lan IF --wan IF [--dmz IF]]
               as root: ask nmb-netd to switch the network mode. Router
               mode needs --lan and --wan (and takes --dmz): netd puts its
               firewall with NAT on the WAN in place, keeps SSH and the web
               port open on the link you use now and turns IPv4 forwarding
               on only when that is verified; addresses and DHCP on the LAN
               stay yours. Bridge mode is refused (not built yet). It prints
               one JSON line with a change id. The change is undone after
               300 s, also by a restart, unless it is confirmed.
  --mode-confirm ID
               as root: keep the change ID made by --mode.
  --wifi scan|connect|disconnect|status
               as root: drive nmb-netd's Wi-Fi station on the interface of
               [wifi] manage (none by default; an interface netplan or
               NetworkManager manages is refused). connect joins the
               network of [wifi_uplink] ssid and password (WPA2/WPA3-
               Personal, or open without a password); scan starts a scan;
               disconnect leaves the network. It prints the station's state
               as one JSON line, never the password.
  --verify-report FILE [SIG]
               check that a report (dossier or CSV) was signed by a box
               and not changed since: the signature is the file's last
               line, or the separate file SIG. Prints GOOD or BAD and the
               key's fingerprint; compare it with the key in the footer
               of a report you got from your box. Needs no root.

Exit status: 0 for --help, --version, --donate, a daemon stopped by SIGTERM,
SIGINT or SIGQUIT, --status when the daemon answered with a fresh record
in the state ok, --results and --outages when every row was printed
(also none), --speedtest when every row of the test is ok,
--speedtest-cancel when the daemon answered, --speedtest-direct when its
run ended well, --web-password and --web-password-clear when the
file was written or removed, --config-* when done, --mode and
--mode-confirm when netd took the change, --wifi when netd answered
without an error, --verify-report when the signature is good; 2 for any
other use; 1 when the output cannot be written, the build information is
missing, the daemon cannot start (no seccomp filter, run folder refused,
another instance running), --status found no daemon, a record that is
not fresh, or a state other than ok, --results or --outages could not
ask the daemon or got a bad answer, --speedtest was refused, could not
ask the daemon or had a row that is not ok, --speedtest-direct failed,
or --web-password, a --config-*, a --mode or a --wifi command was refused
(its reason code on stderr), or --verify-report found no good signature;
70 after a panic.
```
<!-- nmbd-help-full-end -->

## Options

| Option | Does | Output | Exit code |
| :--- | :--- | :--- | :--- |
| `-h`, `--help` | prints the usage above | stdout | 0 |
| `--version` | prints the build information, one `key: value` line each | stdout | 0 |
| `--daemon` (router build) | runs the router daemon until SIGTERM, SIGINT or SIGQUIT; see below | log lines on stdout | 0 after a clean stop, 1 when it cannot start, 70 after a panic |
| `--daemon` (full build) | the same daemon body on the places of a PC or Pi; see "The full build" below. It starts only with its seccomp filter installed; where the kernel cannot install it (no seccomp, QEMU user mode) it prints `nmbd: sandbox unsupported: seccomp filter not installed; refusing to start` | log lines on stdout; the refusal on stderr | as the router build; 1 for the refusal |
| `--status` (router build) | asks the running daemon for its status record and prints it as `key: value` lines; see below | the answer on stdout, a code on stderr when the daemon could not be asked | 0 for a fresh record in the state `ok`, 1 for every other outcome, 70 after a panic |
| `--status --json` (router build) | the same answer as one JSON object | stdout, stderr | as `--status` |
| `--status [--json]` (full build) | the same client, as root or as user `nmbd`; the same refusal line where the filter cannot be installed | as the router build | as the router build; 1 for the refusal |
| `--results` (router build) | asks the running daemon for its speed test rows and prints each as one JSON line, oldest first; see below | the rows on stdout, a code on stderr when the daemon could not be asked | 0 when every row was printed (also none), 1 for every other outcome, 70 after a panic |
| `--results` (full build) | the same client, as root; the same refusal line where the filter cannot be installed | as the router build | as the router build; 1 for the refusal |
| `--outages` (router build) | asks the running daemon for the outages it recorded and prints each as one JSON line, oldest first, the open one last; see below | the rows on stdout, a code on stderr when the daemon could not be asked | 0 when every row was printed (also none), 1 for every other outcome, 70 after a panic |
| `--outages` (full build) | the same client, as root; the same refusal line where the filter cannot be installed | as the router build | as the router build; 1 for the refusal |
| `--speedtest` (router build) | asks the running daemon for a person's speed test against the iPerf3 servers of `nmb.conf`, waits for its end and prints each of its rows as one JSON line; see below | the rows on stdout, a code on stderr | 0 when every row is `ok`, 1 for every other outcome, 70 after a panic |
| `--speedtest-cancel` (router build) | asks the running daemon to stop its running and waiting speed tests and prints its answer as one JSON line | stdout, a code on stderr when the daemon could not be asked | 0 when the daemon answered, 1 otherwise, 70 after a panic |
| `--speedtest`, `--speedtest-cancel` (full build) | the same clients as the router build, as root: they ask the running service (its engine, data cap and one-at-a-time rule; the rows are stored); the same refusal line where the filter cannot be installed | as the router build | as the router build; 1 for the refusal |
| `--speedtest-direct` (full build) | for diagnosis: runs one LibreSpeed test in the foreground, without the daemon (package M-17), and prints one JSON line per engine; nothing is stored, the daemon's cap does not count it; behind the same seccomp requirement as every other mode, so the same refusal line where the filter cannot be installed | stdout, a code on stderr | 0 when the run ended well, 1 otherwise or for the refusal |
| `--speedtest-direct` (router build) | prints "--speedtest-direct is not available in this build" and the usage | stderr | 2 |
| `--web-password`, `--web-password-clear` (full build) | the same client as the router build, as root, on `/etc/nmb/web-login` (root, the group of user `nmbd`, 0640). Setting is refused with a reason code unless root finds the daemon's user (see "The full build"): `no_user_nmbd`, `state_folder_missing`, `state_folder_not_a_folder`, `state_folder_not_of_nmbd`, `state_folder_mode`, `run_folder_not_of_nmbd`; clearing always works. The same refusal line where the filter cannot be installed | as the router build | as the router build; 1 for a refusal |
| `--config-list [section]`, `--config-get key` (full build) | as root: every active key of `nmb.conf` (or one section, or one key by its `nmb.conf` or API name) with its English label and help (generated from `spec/config/keys.json`), type, range or allowed words, default, apply (at once or after a restart), timed confirm, state (`settable`: a key of the web page's table; `read only`: the build reads it from `nmb.conf` only; `not in this build`) and value with its source (`default`, `file`, `web`, `invalid`, `unreadable`); a secret only as `set` or `not set`. Refusals on stderr: `config: refused: root only`, the daemon user's reason codes as `--web-password`, `unknown_key`, `unknown_section`; a bad name (not `[a-z0-9_.]`, over 64 bytes) exits 2 | stdout; the refusal on stderr | 0, 1 for a refusal, 2 for a bad name |
| `--config-set key=value` (full build) | as root: one settable key, checked by the web page's own table (same ranges, same refusal codes) and written to the web page's override file `/var/lib/nmbd/web-settings.conf` (user `nmbd`, 0600), read by the daemon at its next speed test; no password re-check (root). Never prints the value. Refusals: `not_settable_on_this_build` (every key that is not settable: root's `nmb.conf` only, or not read by this build, or a secret/access key), `invalid_value: <key>: <code>`, `web_actions_off` (`[web] actions` does not allow it), `unknown_key`, `save_failed`; a value over 512 bytes or with a control character, or a name that is not `key=value`, exits 2. A usage error with `--config-set` never repeats its value | one line on stdout (`config-set: <key> saved` or `unchanged`); the refusal on stderr | 0, 1 for a refusal, 2 for misuse |
| none, an unknown option, an extra argument, `--daemon` with another option, `--status` with another option than `--json`, `--json` without `--status`, `--results`, `--outages`, `--speedtest` or `--speedtest-cancel` with another option | prints the reason and the usage | stderr | 2 |

The standard Go flag syntax applies, so `-help` and `-version` are accepted as well. When `--help` and
`--version` are both given, the usage is printed.

`--version` prints these keys in this order: `version`, `module`, `go`, `os`, `arch`, `goarm` (arm only),
`gomips` (mips and mipsle only), `cgo`, `revision`, `commit-time`, `modified`. The values are what the Go
toolchain recorded in the binary; a value it did not record is printed as `not recorded`. No version number is
invented: the version is the one Go stamps from the git state of the build.

## The full build (PC amd64, Raspberry Pi arm64, arm v7; package P-10a)

**State: startable behind its filter; not installed by anything yet.** The full build has the same daemon
body and clients as the router build (package `internal/routerd`), with the places and parts of a PC or Pi
from `internal/fulld`. As its first statement `nmbd` installs its own seccomp filter (package P-10a-1, owner
decision of 2026-12-02; the lists of linux/amd64, linux/arm64 and linux/arm are in `internal/sandbox`, how
they were made and every allowed call with its reason in `docs/briefs/P-10a-1-notes.md`). The daemon body is
entered only with the proof that the filter is installed. Where the kernel cannot install it (a kernel
without seccomp, another architecture, QEMU user mode), every mode of the full build but `--help` and
`--version` prints

```text
nmbd: sandbox unsupported: seccomp filter not installed; refusing to start
```

on stderr and exits with 1; it opens nothing before that. That holds for `--speedtest-direct` too: the
foreground speed test is no way around the filter. The filter answers a call outside its list with `EPERM`
(a call from another architecture ends the process); it cannot fence paths, which the unit's
`ProtectSystem=strict` and the daemon's own user do.

| What | Where (full build) | Made by |
| :--- | :--- | :--- |
| run folder: markers, `probe.txt`, `ctl.sock`, crash file | `/run/nmbd/`, mode 0750, user `nmbd` | systemd, `RuntimeDirectory=nmbd` |
| state folder: minute files `pm-*.txt` (one per UTC hour, at most 64 KiB each), outage files, speed test rows and usage | `/var/lib/nmbd/`, mode 0700, user `nmbd`; every file 0600 | systemd, `StateDirectory=nmbd` |
| settings | `/etc/nmb/nmb.conf`, root's | the owner |
| web page's password hash | `/etc/nmb/web-login`, root, group of user `nmbd`, 0640 | `nmbd --web-password` |
| user | `nmbd`, a system user; id 372 is asked for, another one is taken when it is in use (`packaging/sysusers.d/nmbd.conf`) | systemd-sysusers |

**Whose the folders are.** The daemon takes its own uid and gid and refuses a run folder that is not owned
by that uid (`run_dir_refused`). A command started by root (`--status`, `--results`, `--outages`,
`--speedtest`, `--web-password`) does not take whoever owns `/var/lib/nmbd`: it reads the user named `nmbd`
from `/etc/passwd` (the whole file, at most 1 MiB, no name service) and takes that uid and gid only when
`/var/lib/nmbd` is a folder of that uid with mode 0700 exactly and `/run/nmbd`, when it exists, is that uid's
too. Otherwise nothing is opened, only root is a peer of the control socket, and `--web-password` answers
`web-login: refused: <reason>` (the codes are in the options table). The peers of the control socket are the
daemon's own user (status only) and root (status, results, outages, speed test). Both folders are apart from
the Python version's `/run/nmb` and user `nmb`, so both versions can run on one box.

**What it measures** is the same as on the router: the four default targets of `[probe] targets` every
500 ms over the datagram ICMP socket, minute summaries, outages, and iPerf3 speed tests on request
(`--speedtest`) and on the schedule of `nmb.conf`, with the router's limits. The probe keys of `nmb.conf`
are not read yet (as on the router). The service runs iPerf3 only: LibreSpeed is the foreground
`--speedtest-direct` until the service's runner takes more than one engine (package M-04).

**The ping socket.** The datagram ICMP socket needs no capability, but the kernel gives it only to groups
inside `net.ipv4.ping_group_range`. No file of the package sets that range for everyone. The install step
`packaging/nmbd-ping-range.sh` (as root, after systemd-sysusers) changes nothing when the range already holds
the group of user `nmbd`; writes the drop-in `90-nmbd-ping.conf` with exactly that one group when the range is
the kernel's default `1 0`; and otherwise changes nothing and says that the administrator must decide
(exit 3). Without the socket the daemon keeps running: the record is `degraded` with the error
`probe_unavailable` and `probe: icmp_not_permitted`, and the line `probe_unavailable` names the reason.

**The state folder in the record.** The record names the state folder `disk` (`probe_store`, `outage_store`,
`results_store`, `usage_store`; the probe's write-error counter is `probe_disk_write_errors`), never `usb`,
which is the router's data stick. The folder must be there: while minutes, outages or rows cannot go to it
(missing, another owner or mode, a link), the daemon goes on measuring into the run folder and memory, and the
record is `degraded` with `probe_store_unavailable`, `outage_store_unavailable` and
`results_store_unavailable`. On the router a missing stick stays a normal state (`ok`, `ram`, `memory`).

**The unit** is `packaging/systemd/nmbd.service`: `Type=simple`, user `nmbd`, no capability, no other unit
named (no `network-online.target`), `Restart=on-failure` after 3 s, at most five starts a minute, and the
hardening the daemon's work allows (`ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, `PrivateDevices`,
`DevicePolicy=closed`, `ProtectProc=invisible`, `ProtectControlGroups`, `ProtectKernelModules`,
`ProtectKernelTunables`, `ProtectKernelLogs`, `ProtectHostname`, `RestrictAddressFamilies=AF_UNIX AF_INET
AF_INET6`, `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`, `LockPersonality`,
`MemoryDenyWriteExecute`, `SystemCallArchitectures=native`, `RemoveIPC`, `UMask=0077`). Left out with their
reasons in the unit file: `SystemCallFilter` (the daemon's own filter), `ProtectClock` (it blocks the
`adjtimex` the daemon reads the clock-sync state with), `ProcSubset=pid` (it hides the boot id, uptime,
`tcp_rmem` and the routing table), `IPAddressDeny`, `PrivateNetwork`, `PrivateUsers`. `systemd-analyze
security --offline` (systemd 262) gives 2.9 OK; the unit before the hardening had 5.8 MEDIUM. The unit is not
installed by anything yet and was never started by a real systemd. No file of the package names SSH, a firewall tool or a network configuration path.

**Where it ran under its filter (2026-12-02, package P-10a-1):** the daemon body through
`tools/general/fullprobe` (its lines say `"sandbox_state":"installed"`), on fresh folders under `/tmp` with
made-up settings, for more than 10 minutes each: on the real x86-64 laptop (kernel 6.18; 4924 echo requests
to the four default targets, 4919 answered, 1 lost), on the real Raspberry Pi 4 as arm64 (kernel 7.0; 5044
sent, 5039 answered, 1 lost) and on the same Pi as a 32-bit arm v7 program (5044 sent, 5035 answered, 6
lost), each with the web page and a login, the three clients and one iPerf3 test on request (on the Pi over
the wired LAN: 933 Mbit/s down, 940 up), and with no process ended by the filter. The shipped
`nmbd --daemon`, started by hand on both machines, installed its filter and then refused its missing run
folder (`run_dir_refused`), as it must without an install. The foreground LibreSpeed run (then `--speedtest`, now `--speedtest-direct`) ran
under the filter on x86-64 only, against a made-up local server. Not run: the unit under systemd, arm v7 hardware or a
32-bit ARM kernel, the LibreSpeed run under the filter on arm64 and arm. The table and the full list of what
never ran: `docs/briefs/P-10a-1-notes.md` section 9.

**Where it ran before the filter existed (2026-12-02, commit ba686e3):** never as `nmbd --daemon` (it refused
then), and never under a seccomp filter. The daemon body with these parts ran through the test helper
`tools/general/fullprobe` (built with the tag `nmbprobe`, never packaged; its lines say
`"sandbox_state":"unsupported"`), each time on a fresh folder under `/tmp` with made-up settings, for 130 s:

| Machine | Ping (four default targets, 500 ms) | iPerf3 test on request | Start | Memory (RSS) |
| :--- | :--- | :--- | :--- | :--- |
| real x86-64 laptop (Bazzite, kernel 6.18) | 964 sent, 960 answered, 0 lost at 120 s; whole minute: 120 of 120 to each target | ok, against an iperf3 3.16 server on the same machine by its LAN address (no wire: 21.6 Gbit/s down, 25.7 up, a figure of the machine, not of a line) | 4 ms to the run marker | 9.5 MB |
| real Raspberry Pi 4 (Ubuntu 26.04 arm64, kernel 7.0) | 964 sent, 959 answered, 1 lost by timeout at 120 s | ok, over the wired LAN against that laptop's iperf3 3.16 server: 933 Mbit/s down, 941 up, `cpu_limited` false | 3 ms | 8.1 MB |

The four requests still in flight at the status reading are neither answered nor lost yet. On both machines
the record was `ok` with no error and named the stores `disk`. The package's tests and the cases of the
install step ran on both machines from compiled test binaries. The start figure (REQ-RM-0004: under 1 s on
a PC) is this helper's `start_ms` line and no test: a test may not read the real clock (the hermetic rule),
and on a fake clock a start takes no time at all. Under QEMU user mode on the build PC (arm64 and arm v7)
the package's tests ran. Not run: the unit under systemd, a run as user `nmbd` or as root, a start as
`nmbd --daemon`, `--speedtest` through the product's own client, `--speedtest-direct`, a scheduled speed
test, a real outage, a run across midnight, arm v7 hardware, the install step on a machine, and the Phase 0
comparison with Python's `nmb-probe`.

## The router daemon (`--daemon`)

Started by the init script `/etc/init.d/nmbd` under procd and ujail as user `nmb`, never by hand.

- It refuses to start unless its own seccomp filter is installed: one line on stderr,
  `nmbd: sandbox <state>: seccomp filter not installed; refusing to start`, exit code 1. Nothing is opened
  before that check, and no option, variable or file turns it off: the daemon's code can only be entered with
  a proof that the filter was installed, which nothing but the installation itself can make. The daemon then
  asks the kernel once whether the filter really refuses a call it must refuse; if not, the line is
  `nmbd: sandbox installed: seccomp filter not enforced; refusing to start`, exit code 1.
- It uses the run folder `/tmp/nmb/nmbd` (RAM), which the init script makes: `/tmp/nmb` owned by root with mode
  0755 and `/tmp/nmb/nmbd` owned by `nmb` with mode 0750. `/tmp/nmb` is a small tmpfs of its own (64 KiB, 32
  names), which the init script mounts once per boot and never unmounts, so that what nmbd writes can never
  fill the RAM; another mount already there is refused (`nmbd: /tmp/nmb is a mount that is not the run
  folder's own (size=64k tmpfs); refusing to start`), and so is a mount that fails. Each file it writes is at
  most 16 KiB (the `fsize` limit). When the folder is full, writes fail and the daemon goes on as below. A folder that is missing, a link, or has another owner
  or mode is refused (`nmbd: run_dir_refused: ...`, exit code 1); nothing is made elsewhere. A second instance
  exits with `nmbd: already_running`, exit code 1.
- It writes two files there, each at most 1 KiB: `run.json` (start and clean stop of this run) and
  `starts.json` (starts in this boot, how many earlier runs did not stop cleanly, and which start counted
  last), and makes the control socket `ctl.sock` (mode 0660, owner and group `nmb`), which a later start
  replaces. Nothing is written to flash. The two files are written right after the folder is locked, before
  the slow part of a start, so that a start that is killed while it prepares is still counted.
- Crashes (RT-1043b4): right after the folder is locked, the daemon puts `crash.txt` there on its descriptor 2
  and keeps the old one for its own stderr lines. What the Go runtime prints when the process dies (a fatal
  error, an unrecovered panic, SIGABRT) then lands in `crash.txt`, cut at 16 KiB, and not in the system log.
  The next start (procd starts it again after 30 seconds) copies a non-empty `crash.txt` to `lastcrash.txt`
  (one file, replaced at each crash), empties `crash.txt` and writes one `crash_trace` line: level `crit`,
  `bytes` of the trace, and its first line masked in `err` (at most 160 bytes). Read the whole trace as root
  with `cat /tmp/nmb/nmbd/lastcrash.txt`; it is lost at a reboot. If the crash file cannot be set up, the
  descriptor stays the pipe (the runtime's text reaches the log as before) and the state is `degraded` with
  `run_write_failed`. A crash before the daemon's first statement (the runtime cannot start, for example under
  a too small `data` limit) still writes the runtime's text to the log: nothing in the process runs early
  enough to move it.
- The boot id comes from the kernel's `/proc/sys/kernel/random/boot_id` and the time since boot from
  `/proc/uptime` (steps of 10 ms). With them the restart reason is `clean` when the run before this start, in
  the same boot, stopped cleanly, and `unknown` in every other case (the first start of a boot, a kill, a
  crash, a power cut: they cannot be told apart from files in RAM). While either file cannot be read, lines
  and files carry no boot id, nothing is counted, and the status command answers `unknown`, `boot_unknown`.
- Log lines go to stdout, one JSON object per line (at most 512 bytes), UTC, with secrets masked; procd sends
  them to the system log. Events: `component_start` (with `reason`: `clean` or `unknown`, and `starts` and
  `unclean`), `sandbox_state`, `status_listen_ok`, `status_listen_failed`, `signal_ignored`,
  `run_write_failed`, `status_publish_failed`, `crash_trace`, the notices of the control socket (`ipc_refused`,
  `ipc_peer_unknown`, `ipc_frame_refused`, `ipc_busy`, `ipc_idle_closed`, `ipc_answer_timeout`,
  `ipc_accept_failed`: one line per kind and tick, with how many there were and the uid, the verb and the code
  of the last one, never a client's own text), `log_dropped`, `component_stop`, `panic`. Lines carry
  `"clock":"unsynced"` while the kernel does not say that its clock is synchronised. At most 30 lines are written
  in any 60 seconds, and the daemon never waits for stdout: lines over the cap, and lines made while stdout
  takes nothing, are dropped, counted, and named in one `log_dropped` line (or in the stop line) afterwards.
  A line equal to one written less than 60 seconds ago is not written and not dropped: it is counted, and the
  next written line of that kind carries the count as `repeated`.
- SIGTERM, SIGINT and SIGQUIT stop it cleanly (exit code 0) within 2 seconds, also while stdout and stderr
  are blocked and whatever the clients of the control socket do: the run marker is written first, before
  anything that can wait, and the status says `stopping`; then, inside 1.8 seconds in all, the socket's server is
  closed (waited for for half a second at most), the speed result store is closed (0.3 s at most), the probe
  ends (below), and the stop line is waited for (half a second at most, a tenth of a second at least). A part that did not end in its share
  is named in the stop line as `stop_cut` (`probe`, `recorder`, `speed_runner`, `speed_store`).
  Before the stop returns, the writes to the data stick are sealed: the speed result store before its close is
  waited for, the probe's recorder (minute files, `probe.txt` in the run folder, the outage list and state
  file) when its share is over, on every way out of the stop. From the seal on no write starts: a speed test
  or a recorder the stop had to leave (`stop_cut: speed_runner`, `recorder`, `probe`) keeps what it still
  has in memory, and that ends with the process. A write that was already under way when the seal came is
  not taken back: on a stick that hangs inside that write it is finished whenever the stick answers, which
  can be after the stop line (for `usage.json` and the outage state file, which are replaced by a rename,
  only a temporary file `.<name>.<pid>.<hex>.tmp` is on the stick until then; one that a kill left there is
  removed at nmbd's next start, the store's also when the stick comes later). A speed test cut by the stop this way is not counted in
  the data usage: the cap then undercounts by what that one test moved (at most one run against one server
  per such stop), and its row is not on the stick.
  SIGHUP is logged and ignored. No line on stderr is waited for longer than half a second either, so a
  refused start and a panic end the process within about a second whatever the two pipes do; a line that
  could not be written in that time is lost.
- A panic is one line and exit code 70: the `panic` log line with the masked text, or, when no log line can
  be written, `nmbd: panic` on stderr. Of the panic's text at most the first 4096 bytes are read and at most
  160 bytes written; a longer text keeps only its complete lines within those 4096 bytes (a first line longer
  than that gives `panic text withheld: its first line is longer than the bound`), and the line then names
  the text's length as `text_bytes`. A fatal error of the Go runtime itself (out of memory, a deadlock)
  is printed by the runtime without masking: its fixed text and the stack with function names and argument
  words, no log text; once the folder is open it goes to `crash.txt` (above), before that to stderr.
- It serves its status record on the control socket (verb `status.get` only; no other verb, no stream).
  The record is confirmed every 5 seconds and its figures are renewed every 15 seconds; it counts as fresh
  for 15 seconds. Only three users may ask: `nmb` itself, root, and `nmbbot` (uid 373, the Telegram bot of
  package RT-BOT-1, a program of its own: `docs/cli/nmb-bot.md`), which is answered on `status.get` and
  refused on every other verb. The user comes from the kernel
  (`SO_PEERCRED`); any other is refused and the refusal is logged with its uid. At most 32 connections are
  open, 8 per user; an idle one is closed after 30 seconds. A client that stalls, floods or never reads cannot
  hold up the daemon or its stop.
- A file that cannot be written (`run.json`, `starts.json`, the crash files) or a socket that cannot be made does not stop
  the daemon: the state is `degraded` with the error `run_write_failed` or `status_listen_failed`. The
  socket is tried again once every 60 seconds; a file is not written again.
- Not in this build: the settings file (the probe's targets are the fixed defaults below), the outage
  record, the Local Gateway and ISP First Hop targets, a results database, a version number (the status shows the build's `revision` and
  `commit_time` instead), a log file or a log level that can be changed, evidence of a crash that survives a
  reboot, and `status.watch`.

## The ping probe of the daemon (package M-01)

- Targets: the four public resolvers of the default `[probe] targets` (1.1.1.1, 8.8.8.8, 9.9.9.9,
  185.222.222.222), each pinged every 500 ms over the default route (the router's WAN), one ICMP echo request
  of 64 bytes, timeout 1.5 s. Every due request is one of: answered (its round trip, from the kernel's receive
  timestamp when the wall clock was stable, else from the monotonic clock); lost by timeout (no answer within
  1.5 s); lost unsendable (the network refused the send: ENETUNREACH, EHOSTUNREACH, ENETDOWN, EHOSTDOWN,
  ENODEV, EADDRNOTAVAIL, and EPERM: the router itself refused it, e.g. a local nft output drop (IPv4 only: on IPv6 the ping socket's send succeeds after a local
  drop, as the kernel drops the error, and the request ends lost by timeout); no route, link
  down; counted as lost like a timeout, because the line cannot be used,
  and counted apart so that it reads as "nothing left the box"); not measured (a fault of the probe or the box:
  any other send error such as EACCES, EINVAL, EMSGSIZE, ENOBUFS, EAGAIN, ENOMEM, no socket, or a request in flight when its socket
  ended; no sample at all, so the line is never blamed for it); dropped (not sent because the minute's buffer
  was full, after the wall clock went back). Duplicate, late and foreign replies never count; they are counted
  in the status.
- The socket is a datagram ICMP ("ping") socket: no raw socket and no capability is used. The kernel gives it
  only to a group inside `net.ipv4.ping_group_range`; the init script sets the kernel's default `1 0` (no
  group) to `372 372` (nmb's gid alone), leaves a range that holds 372, and leaves any other value as the
  administrator set it, with one line in the log. Without the socket the status is `degraded` with the error
  `probe_unavailable`, `probe: icmp_not_permitted` (or `socket_failed`), the log has one `probe_unavailable`
  line, and the socket is tried again every 60 seconds.
- Each minute (UTC) is finished 1.6 s after its end, per target: `sent`, `lost` (= `lost_timeout` +
  `lost_unsendable`), `not_measured`, `dropped`, and over the answered
  requests the round trip `min`, `avg` (floor of the mean), `max`, `p95` (nearest rank), the jitter (mean
  absolute difference of consecutive answered round trips in send order, the figure Python stores in
  `ping_minute`) and the RFC 3550 jitter (the estimator J += (|D| - J)/16 over the same differences, carried
  from minute to minute, its value at the minute's end). A sample belongs to the minute of its send time. A
  figure that was not measured is left out, never 0. At a stop the requests in flight are resolved
  (1.5 s at most, and no longer than the stop's share leaves, about 1.3 s) and the minute that is over is
  written; the minute still open is not. When the share runs out first, that minute is not written either
  and the stop line says `stop_cut: probe`. A minute without
  samples (`sent` 0: every due request failed locally, e.g. `ENOBUFS`, or was dropped) is not written either,
  as no minute is without a socket (brief M-01 3.6.2, REQ-CL-0152): it has no line in the minute files and no
  `probe_<n>`, and its gaps are counted in `probe_<n>_why`, `probe_<n>_total` and `probe_not_measured`. The first minute after
  a start is short.
- Log lines of the probe: `probe_start`, `probe_socket_open` (with `stamps`: `new`, `old` or `none`, and the
  receive buffer), `probe_unavailable` (with `reason`), `probe_send_failed` (with `errno`, once per new errno
  code of a failed send), `probe_not_measuring` (with `reason`: the errno code or `no_samples`) and
  `probe_measuring`, `probe_first_minute` (once per start), `probe_store` (when the place of the minute files
  changes). There is no line per minute.
- Status details of the probe (after the daemon's own): `probe` (`ok`, the reason there is no socket, or
  `not_measuring`: the socket is open but no request became a sample since the last 5-second tick; the state
  is then `degraded` with the error `probe_not_measuring`, as it is with `probe_unavailable` without a
  socket), `probe_stamps`, `probe_targets`, `probe_minutes` (target-minutes finished since the start: one for every
  target and minute in which a request to it was sent, so 8 after two minutes of four targets), `probe_minute` (the
  start of the latest finished minute, RFC 3339 UTC); per target `probe_<n>` (its latest minute, absent when that minute had no samples:
  `<address> sent <n> lost <n> rtt_us <min>/<avg>/<max>/<p95> jitter_us <n> rfc3550_us <n>`, the figures that
  were not measured left out), `probe_<n>_why` (only when that minute had losses or gaps:
  `lost_timeout <n> lost_unsendable <n> not_measured <n> dropped <n>`, and `nothing_left_the_box` when every
  loss was unsendable) and `probe_<n>_total` (since the start: `sent answered lost_timeout lost_unsendable
  not_measured`); `probe_store` (`usb` or `ram`), `probe_send_error` (the errno code of the last send that
  failed, e.g. `enetunreach`); the totals `probe_sent`, `probe_answered`, `probe_lost_timeout`,
  `probe_lost_unsendable`, `probe_not_measured` always, and when not 0 `probe_dropped`, `probe_ticks_skipped`,
  `probe_foreign`, `probe_late`, `probe_duplicate`, `probe_rtt_kernel`, `probe_rtt_mono`,
  `probe_minutes_dropped`, `probe_ram_write_errors`, `probe_usb_write_errors`.

### Probe minute files (format 2)

- `/tmp/nmb/nmbd/probe.txt` (RAM, always): the header and the most recent minutes of every target, at most
  4 KiB (about 16 minutes of the four targets), rewritten atomically after each finished minute; owner `nmb`,
  mode 0640. Lost at a reboot.
- `/mnt/nmb-data/nmb/pm-YYYYMMDDTHH.txt` (the USB data stick, when it is mounted): every minute, appended, one
  file per UTC hour (about 13 KiB for the four targets), each file at most 15 KiB; when a file is full the
  hour goes on in `pm-YYYYMMDDTHH-2.txt` and so on (at most 9 parts). The folder is opened anew for every
  write, so a stick that was pulled is never written through an old handle; while no stick is mounted the
  minutes are only in RAM (`probe_store: ram`). Nothing is deleted on the stick: about 320 KB a day.
- Every file starts with the line `#nmb-probe-minutes/2`; a reader refuses a file whose header it does not
  know. Every other line is one target's minute, fourteen fields parted by one space:

  `<minute> <target> <sent> <lost> <lost_timeout> <lost_unsendable> <not_measured> <dropped> <rtt_min_us> <rtt_avg_us> <rtt_max_us> <rtt_p95_us> <jitter_us> <jitter_rfc3550_us>`

  `minute` is the minute's start in seconds since 1970-01-01 UTC, `target` the address (canonical text, never
  the unspecified address), the rest decimal whole numbers; `-` is a figure that was not measured (no answer:
  no round trip; fewer than two answers: no jitter). `lost` = `lost_timeout` + `lost_unsendable` and is part of
  `sent`; `not_measured` and `dropped` are due requests that are no sample. A minute with `lost_unsendable` =
  `lost` = `sent` is one in which nothing left the box (no route, link down). `sent` is at least 1: a minute
  without samples has no line. Examples:
  `1795168860 1.1.1.1 120 0 0 0 0 0 8123 9001 15000 11000 230 410`; a router without a route:
  `1795168860 1.1.1.1 120 120 0 120 0 0 - - - - - -`. Lines are in the order the minutes finished. Format 1
  (header `#nmb-probe-minutes/1`, written by 78c4e75 to 0cf5d8c) had ten fields, without the four counts after
  `lost`. A later format gets a new header; this one does not change.

## Outages and loss pattern (package M-02a)

The daemon judges every outcome of the probe as it becomes known; nothing waits for a minute or a file.

- **Outage.** The line is down when, from one moment on, every target is proven lost for at least 15 seconds
  (measured on the monotonic clock, not in ticks): each has a run of consecutive lost requests of at least 3
  probes that reaches that far, and no request sent inside it is still waiting for its answer (a request in
  flight proves nothing; the decision waits for it). A request the network refused to send (no route, link
  down) is lost like one that timed out. A request that was not measured (a fault of the probe or the box) is
  neither: it ends the target's run and never opens an outage. A target that is not measured at present
  proves no loss; an outage opens without it only when it has no request in flight and has not answered
  since the outage's start (so one unmeasured request of a target that answers opens nothing).
- **Time nobody observed is never outage time.** When the probe sent nothing to a target for more than 1.5 s
  (it stalled), that target's run ends; when that happens while an outage is open, or when no target was
  measured for more than 1.5 s, the outage ends at its last proven loss with `end: probe_stopped`. A line
  that is still down opens a new outage once 15 s are proven again. The hole is told by the times the
  requests were sent, whatever the order in which their results come. So no outage and none of the 15 s
  reach over a stall of the probe, however long it was, and every such hole is counted in `outage_gaps` (once
  for each target). A request that was not measured ends its target's run at its own send time in the same
  way. After a restart of nmbd the stop is judged again at the new probe's first result: an outage is carried
  on only when that request was sent at most 120 s after the last loss the run before had saved.
- **In the order the requests were sent.** The results of the pings come in the order their outcomes are
  known: a timeout 1.5 s after its request, an answer after its round trip, a refused send at once. The
  daemon judges them in the order the requests were *sent*: a result is taken when every request sent before
  it has its outcome. So the same pings with the same outcomes give the same outages, starts, ends and
  counts, however the outcomes were interleaved; the price is that an outage's start and end are logged up
  to one echo timeout (1.5 s) after the result that decides them is known.
- **Start and end.** The outage starts at the send time of the latest first loss among the targets (the moment
  from which every target was lost), not when the threshold was reached; it ends at the send time of the first
  answered request, in the order the requests were sent. The requests sent before the end that are still
  waiting for their answer then are losses of the outage when they time out: the end is decided, and the row,
  the `outage_end` line and `outage_last` are made, when the last of them is known, up to one echo timeout
  (1.5 s) after the answer; the row is never changed afterwards. Meanwhile the line state is `up` already,
  `outage_current` still shows the outage, and the state file on the stick keeps it. `duration_ms` is measured on the monotonic clock and `end_ts` is `start_ts` +
  `duration_ms`; a wall clock that steps during the outage changes neither (the row says `clock_step`). One
  outage is open at a time. A full loss shorter than 15 s is no outage; it is counted as a loss episode.
- **Loss episodes** (counters only): a run of consecutive lost requests of one target, and for the line the
  time in which every target is inside such a run. An episode whose first and last loss are at least 5 s apart
  is `macro`, else `micro`. An outage is one line macro episode. Episodes are counted in the order in which
  the requests were sent, whatever the order in which their outcomes became known: a request that times out
  after a later one was answered belongs to the run before that answer (one loss burst is one episode; one
  outage is one episode of each target), and the 5 s are measured between the first and the last lost
  request. For that an episode is counted when every request sent before its end has its outcome, up to one
  echo timeout (1.5 s) after it ended (so an episode that ended in the last 1.5 s before midnight can be
  counted in the next day's `outages_today`). A line episode that touches an outage (it began before the
  outage's end and reaches its start) is that outage's one episode and is not counted beside it. A line
  episode that ends because one target is no longer measured, while another is still lost, is counted when
  it is clear that no outage will start inside it: when that other target's run of losses ends, or a target
  answers; when the daemon stops, what still waits is counted.
- **Codes, never conclusions.** `cause`: `all_targets_lost`, or `internet_lost_gateway_answers` (a local
  gateway target answered; this build pings no gateway yet, so it does not occur). The box says what it
  measured, not whose fault it is.
- **Log lines:** `outage_start` (level `crit`; `start_ts`, `cause`, `lost_timeout`, `lost_unsendable`),
  `outage_end` (`start_ts`, `cause`, `end_ts`, `duration_ms`, `duration_src`, and `end` when no answer ended
  it), `outage_resumed` (an open outage carried over a restart of nmbd), `outage_state_refused` (with
  `reason`: the state file on the stick was not of its form and was not used; or `extra_entries` with
  `entries`: how many of its entries were not used).
- **Status details** (after the probe's): `line` (`up`; `losing`: every target is inside a run of losses
  shorter than the threshold; `down`: an outage is open; `unknown`: no measured request in the last 3.5 s,
  also before the first one), `outage_current` (only while one is open:
  `<start, RFC 3339 UTC> <cause> lost_timeout <n> lost_unsendable <n>`), `outage_last` (the last ended outage
  of this run of nmbd: `<start> <duration> ms <cause>`, then `probe_stopped` when it ended that way; absent
  until one ended), `outages_today`
  (`outages <n> line_macro <n> line_micro <n> target_macro <n> target_micro <n> since <time>`: the counts
  of the day: they begin at the start of nmbd and start again at each UTC midnight, the `since` being when
  they began, given on the wall clock as it now stands. The midnight is worked out once, when the counts
  begin, and awaited on the monotonic clock: a wall clock that is set or steps afterwards drops nothing and
  only moves the `since` shown; a box whose clock was wrong at the start counts to the midnight of that wrong
  clock), `outage_store` (`usb` or
  `memory`) and, when not 0, `outage_write_errors`, `outage_unwritten` (ended outages that are in memory
  only because no stick was mounted when they ended), `outage_unordered` (results that could not be counted
  in the order they were sent: more of them waited for an older request than the daemon keeps, which is the
  requests of one echo timeout and three more per target, or a result came for a request sent before one
  already counted. It is 0 on a box that keeps up; when it is not, the loss episodes and a row's lost
  requests of that time are counted as well as they still can be, no loss twice, and may be off by a few)
  and `outage_gaps` (how often the probe stopped observing: a target's run of losses ended because the probe had
  not sent to it for more than 1.5 s, or an open outage ended because nothing was measured for that long;
  every `probe_stopped` end inside a run of nmbd is counted here. Many of them mean a box too busy to prove
  an outage: outages are then split into several rows or not recorded at all).
- **Where it is kept.** In memory: the newest 64 ended outages and the open one; they are lost when nmbd
  stops. On the USB data stick while it is mounted (`outage_store: usb`; the same checked folder as the speed
  rows, never the flash and never the run folder): the list files and the state file below. Without the stick
  (`outage_store: memory`) an outage that is open when nmbd stops is forgotten.
- **Restart with an open outage** (the state file): when nmbd starts again in the same boot, at most 120 s
  after the outage's last proven loss, and every target is lost once before one answers, the outage is carried
  on (`resumed`, `duration_src: boottime`). In every other case (a longer stop, a reboot, a target that
  answers first, a stall or a stretch without a measurement after the start) the outage ends at its last proven loss with `end: probe_stopped`: what the line did while
  the probe was stopped is not known and is not counted; a line that is still down opens a new outage 15 s
  later.

### Outage files (format 1)

On the data stick, `/mnt/nmb-data/nmb/`, owner `nmb`:

- `outages-YYYYMM.txt`: the outages that started in that UTC month, appended when each ends. The first line
  is `#nmb-outages/1`; a reader refuses a file whose header it does not know. Every other line is one JSON
  object, the row below (without `id`). A file is at most 15 KiB (about 90 rows); the month then goes on in
  `outages-YYYYMM-2.txt` and so on, at most 9 parts; a row that finds no room is counted in
  `outage_write_errors`. Nothing is deleted on the stick. The files are not read back at a start.
- `open_outages.json`: `{"format":1,"outages":[...]}`, rewritten atomically when an outage opens or ends, at
  most once a minute while one is open (its last proven loss), and at a stop. An entry has `start_ts`,
  `last_ts` (the last proven loss), `boot` (the first 8 hex digits of the boot id), `start_boot_ms`,
  `last_boot_ms` (both on that boot's clock), `cause`, `clock` (`unsynced`, or absent), `lost_timeout`,
  `lost_unsendable`, `not_measured`. At most 32 entries and 16 KiB are read (nmbd writes at most one); a file
  that is not strictly of this form is not used at all. Of a file with several entries only the newest
  counts, and it makes one row at most: an entry cannot claim more time than its own counters prove (1.5 s
  for each lost request, and 120 s), and one that proves less than 15 s is not used. The state file and the
  list files are not tamper-proof: whoever can write the stick can write an entry with counters to match, or
  a list line; they are as trustworthy as the stick.

The row (`--outages`, the list files):

| Member | Meaning |
| :--- | :--- |
| `id` | number of the row in this run of nmbd (only in `--outages`; an open outage has none) |
| `start_ts` | start, Unix ms (the wall clock at the first loss) |
| `end_ts` | `start_ts` + `duration_ms`; absent while the outage is open |
| `duration_ms`, `duration_src` | the length and the clock it was measured on: `mono` (one run of nmbd), `boottime` (over a restart, or ended at a restart in a known boot), `wall_uncertain` (the boot was not known) |
| `cause` | `all_targets_lost` or `internet_lost_gateway_answers` |
| `lost_timeout`, `lost_unsendable` | the lost requests of the targets' runs that made the outage, to its end (every one sent from the outage's start to before its end, also those that timed out after the end; none sent at or after the end, and none a target lost after an answer of its own inside the outage; of a target that was already lost when the outage started, also its losses from its own first loss on, as the box knew that run when the outage opened). Of a target that never answered between two outages that follow each other, both rows count the one long run from its first loss, so the rows of such a pair add up to more than the probe counted; `lost_timeout` 0 with `lost_unsendable` above 0: nothing left the box |
| `not_measured` | due requests that were not measured while it was open (absent when 0) |
| `end` | `probe_stopped`: ended at its last proven loss because the probe stopped observing (a restart, a stall, a stretch without a measurement); absent: an answer ended it |
| `resumed` | `true`: carried over a restart of nmbd |
| `clock_step` | `true`: the wall clock stepped while it was open |
| `clock` | `unsynced`: the wall clock was not synchronised at the start, so `start_ts` may be wrong |

Example: `{"start_ts":1795514400000,"end_ts":1795514445500,"duration_ms":45500,"duration_src":"mono","cause":"all_targets_lost","lost_timeout":0,"lost_unsendable":364}`.

## The outages command (`--outages`)

Package M-02a. Run by the owner as root in the ssh session. It writes nothing but its answer.

- It refuses to run without the seccomp filter and checks the run folder and the control socket as
  `--results` does.
- It asks the daemon with the verb `probe.outages` (only the root component may call it) for the ended
  outages it holds in memory (the newest 64 of this run of nmbd), 64 rows at a time, oldest first, and prints
  each as one line of JSON, every character outside printable ASCII escaped; last comes the outage that is
  open, if any (it has no `id` and no `end_ts`). The ids must grow; an answer that breaks that or does not
  decode stops the command with `nmbd: outages_bad_answer`.
- When the daemon could not be asked: nothing on stdout, and one line on stderr,
  `nmbd: run_dir_refused: RUN/nmbd <reason>` or `nmbd: outages_unreachable: <code>`. `nmbd: output_failed`
  when a line could not be written.
- Exit code: 0 when every row was printed (also when there is none); 1 for every other outcome; 2 for a usage
  error; 70 after a panic.

## The status command (`--status`, `--status --json`)

Run by the owner as root in the ssh session. It writes nothing but its answer: no file, no log, no lock.

- It refuses to run without the seccomp filter, exactly as `--daemon` does (the same line on stderr, exit
  code 1), and nothing is opened before that.
- It opens `/tmp/nmb` (owned by root, not writable by others) and `/tmp/nmb/nmbd` (owned by `nmb`, mode 0750)
  as checked folders, takes `ctl.sock` only when it is a socket owned by `nmb`, connects by the socket's name
  inside that folder, and asks the kernel who serves it before it sends anything: any user but `nmb` is
  refused. It waits 1 second for the connection and 2 seconds for the answer.
- The answer is judged with this command's own boot id and boot time. A record older than 15 seconds, of
  another boot or stamped later than this command's own clock is not shown as current: the answer is
  `unknown` with the reason.
- Plain output, one `key: value` line each, the keys never translated, in this order: `daemon` (`ok`,
  `starting`, `degraded`, `failed`, `stopping` or `unknown`); `reason` (only when unknown: `no_answer`,
  `invalid`, `boot_unknown`, `other_boot`, `stale`, `ahead`); then, for a known record, `age_ms` (how old the
  record is), `errors` (how many, then at most six of their codes), `last_restart` (`clean` or `unknown`),
  and the details: `profile`, `pid`, `uptime_s`, `starts`, `unclean`, `sandbox`, `seccomp_default`,
  `gomaxprocs`, `mem_limit_bytes`, `gc_percent`, `rss_kb`, `vm_data_kb`, `go_sys_kb`, `go_heap_kb`,
  `clock_synced` (true when the kernel says so through adjtimex, or when busybox ntpd's hotplug event
  wrote `/var/run/nmb-ntp-synced` from a stratum of 1 to 15 at most 2 h ago, root-owned and writable by root
  alone: `/etc/hotplug.d/ntp/90-nmbd`), `clock_sync_source` (`kernel`, `ntpd` or `none`), `log_write_errors`,
  `revision`, `commit_time`, the probe's and the outage engine's members
(their sections above), and the speed members of package SPD-1:
  `speed_config` (`ok`, `missing` or `unreadable`: how `/etc/nmb/nmb.conf` was read at start),
  `speed_config_issues` (how many keys or lines of the speed sections were not taken), `listening_sockets`
  (how many network sockets nmbd's own user listens on, from `/proc/self/net`; 0 while the web port of package RT-WEB-1 is
  off, which it is in this build; 1 while it listens; more is a fault),
  `results_store` (`memory` or `usb`: where `--results` reads from; `failed` when the store could not be
  opened), `usage_store` (`memory` or `usb`), `usage_reset_at_boot` (`true` while the usage counters are in
  memory only: without the data stick they start at 0 after every boot and every restart of nmbd),
  `results_lost_at_restart` (`true` while the rows are in memory only), `results_bad_lines` (lines of the
  stick's result files that were not rows) and `speed_store_errors` (how many write faults hold). With the
  speed-test runner (package M-04a): `speed_state` (`idle` or `running`), `speed_job_id` (while running),
  `speed_waiting` (person's tests waiting for the lock), `speed_interval_s` (the schedule's interval),
  `speed_last_run_ts` and `speed_next_run_ts` (the last and the next scheduled test, UTC ms; shown only while
  the kernel calls the clock synchronised, never a time of an unset clock), the schedule's members of package
  M-04b (see "The schedule" below): `speed_sched_state` (`off`, `manual`, `not_configured`, `refused`,
  `waiting`, `running`), and when refused `speed_sched_reason` (`config_invalid`), `speed_sched_key` (the key
  whose value was refused; left out when a line was dropped), `speed_sched_issue` (the reader's code: `type`,
  `range`, `enum`, `too_long`, `multiline`, `encoding`, `line_too_long`, `ignored_line`, `section_name`) and
  `speed_sched_line` (the line of the file), `speed_sched_next_in_s` (seconds, from the monotonic clock, to the
  next due test or, while a test is held back, to the next try), `speed_sched_last` (`ok`, `error` or `skipped`
  for a scheduled job, `held` for a due test that was held back), `speed_sched_last_reason` (its code) and
  `speed_sched_last_age_s`, `speed_sched_runs` (scheduled jobs that reached the server since the daemon
  started), and `speed_skip_<reason>` (how often a due test was held back, per reason: `line_down`,
  `line_losing`, `line_unknown`, `busy`, `quiet_window`, `clock_unsynced`, and for a job that reached no
  server `metered_undecided`, `data_count_failed`, `cap_reached`, `daily_limit_reached`,
  `data_budget_reached`, `link_missing`, `other`; one count per
  try, a try every 5 minutes; a count of 0 is left out), and the last
  result: `speed_last_ts` (only from a synchronised clock), `speed_last_status` (`ok`, `error`, `skipped_busy`, or `not_run` for an outcome
  that writes no row), `speed_last_reason` (a reason code), `speed_last_down_bps`, `speed_last_up_bps`,
  `usage_period_known`, `usage_day_known` and `usage_unknown_reason` (whether the data cap's windows were
  counted whole; see the speed test commands), `speed_last_cpu_limited` (the engine used nearly all the CPU it could get, so the rate may be the box's
  limit) and `speed_last_budget_after_window` (a data budget was crossed after the measuring window; the
  value is kept). A value the daemon does not know is left
  out, never printed as 0 (`mem_limit_bytes` and `gc_percent` when the limit is switched off, `clock_synced`
  when the kernel cannot be asked, `revision` and `commit_time` when the build did not record them). The
  details are as of the daemon's last 15-second renewal, so `uptime_s` moves in steps of 15.
- `--json`: one line, `{"known": true, "record": {...}}` with the record of the daemon (`format`,
  `component`, `state`, `seq`, `as_of_ts`, `as_of_mono`, `boot`, `max_age_ms`, `level`, `last_restart`,
  `errors`, `details`), or `{"known": false, "reason": "<code>"}`. A record that is not fresh is not printed.
- Nothing of the daemon's answer is printed as it came: every text is masked like a log line, every byte
  that is not printable ASCII is printed as `?`, a value longer than 128 bytes is cut and ends in `[cut]`,
  and of the details at most 96 members are printed, each a text, a whole number or `true`/`false`; what
  was left out is counted in `details_dropped`. A daemon that was taken over cannot write an escape sequence
  into the terminal.
- When the daemon could not be asked, stdout still has `daemon: unknown` and `reason: no_answer`, and stderr
  one line with the code of what stood in the way: `nmbd: run_dir_refused: RUN/nmbd <reason>` (the folder is
  missing or not what it must be), `nmbd: status_unreachable: unavailable` (no socket, or nobody listens),
  `nmbd: status_unreachable: refused peer_mismatch` (the socket is not `nmb`'s, or not a socket),
  `nmbd: status_unreachable: busy`. `nmbd: output_failed` when the answer could not be written.
- Exit code: 0 when the record is fresh and the state is `ok`; 1 for every other outcome; 2 for a usage
  error; 70 after a panic (stderr: `nmbd: panic`).

## The results command (`--results`)

Package SPD-1. Run by the owner as root in the ssh session. It writes nothing but its answer.

- It refuses to run without the seccomp filter, as `--status` does, and checks the run folder and the
  control socket the same way (the socket must be `nmb`'s and served by `nmb`).
- It asks the daemon with the verb `speed.results` (only the root component may call it: the rows hold
  addresses and server names) for 50 rows at a time, oldest first, until none are left. The rows come from the
  data stick while it is mounted, else from the run folder.
- Each row is printed as one line of JSON. Every character outside printable ASCII is written as a `\uXXXX`
  escape, so the line is plain ASCII and means the same to a JSON reader. The ids must grow from row to
  row; an answer that breaks that or does not decode stops the command with `nmbd: results_bad_answer`.
- When the daemon could not be asked: nothing on stdout, and one line on stderr,
  `nmbd: run_dir_refused: RUN/nmbd <reason>` or `nmbd: results_unreachable: <code>` (for example `refused`
  for a caller that is not root's). `nmbd: output_failed` when a line could not be written.
- Exit code: 0 when every row was printed (also when there is none); 1 for every other outcome; 2 for a usage
  error; 70 after a panic.

### The row format

A row is one JSON object per line. Its members are the columns of the `speedtest` table of brief F-04b
3.5.5 and nothing else, with the same names, units and codes, so that the later import into C-02's database
is a mapping of members to columns:

`id`, `ts`, `trigger`, `status`, `server_id`, `server_name`, `down_bps`, `up_bps`, `ping_us`, `jitter_us`,
`loss_pct`, `result_url`, `raw_json`, `error`, `down_loaded_lat_ms`, `up_loaded_lat_ms`, `bufferbloat_grade`,
`bufferbloat_delta_ms`, `connection_type`, `client_ip`, `client_ipv6`, `server_host`, `server_location`,
`server_ip`, `engine`, `colo`, `bound_iface`, `bound_ip`, `retransmits`, `tcp_window`, `cycle_ts`,
`duration_ms`, `nmb_version`, `box_mode`, `uplink_kind`, `isp_path`, `setup_source`, `client_ip_source`,
`reason_code`, `engine_version`, `bytes_down`, `bytes_up`, `streams_down`, `streams_up`, `ip_version`,
`gate_visible`, `gate_peak_kbps`, `cpu_peak_pct`, `box_uid`, `client_ip_checked_ts`, `connection_type_source`,
`isp_name`, `isp_name_source`, `user_agent_custom`.

- `id`, `ts`, `trigger`, `status` and `engine` are always there. Every other member is left out when its value
  is not known or was not measured (NULL in the table); a member is never 0 or a placeholder for "unknown", and a
  measured 0 is written as 0.
- Times are milliseconds since 1970 UTC; `duration_ms` is monotonic milliseconds; speeds are bit/s; `ping_us`
  and `jitter_us` microseconds; `raw_json` is the engine's own record as a JSON text inside a string.
- `trigger` is `schedule`, `manual`, `telegram` or `web`; `status` is `ok`, `skipped_busy` or `error`;
  `engine` is `ookla`, `cloudflare`, `fastcom`, `rtr` or `iperf3`; a skipped or failed row has a `reason_code`
  and no measured value. Text members are cut to the table's limits, and in `error` control characters other
  than tab and line feed are replaced by U+FFFD. A line is at most 4 KiB.
- `id` grows by one for each row and is never given to two rows: when the data stick comes after nmbd started
  without it, the rows kept in memory get the stick's next ids.

### Where the rows and the counters are

- Results: in nmbd's memory, at most 24 KiB of lines (the oldest rows go first), and while the data stick is
  mounted also a ring of 64 files `results.00.jsonl` .. `results.63.jsonl` of at most 16 KiB each (1 MiB) in
  `/mnt/nmb-data/nmb`. Nothing is written into the run folder `/tmp/nmb/nmbd` (its tmpfs is 64 KiB and 32
  names, kept for the markers and the crash file). Without the stick the rows are lost when nmbd stops
  (`results_lost_at_restart: true`). On the stick, when a file is full the next one is emptied and written;
  the oldest rows go first; no file is larger than 16 KiB (procd limits every file nmbd writes to 16 KiB).
  When the stick comes, the rows in memory it lacks are copied to it.
- Usage counters: one file `usage.json` (`{"format":"nmb-speed-usage/1", "day_start_ts", "day_bytes",
  "period", "period_start_ts", "period_bytes", "unsynced_bytes", "links": [{"link", "day_bytes",
  "period_bytes"}], "updated_ts"}`): the bytes the speed tests moved in the current UTC day and the current
  `[data_cap]` period, in total and per link; bytes counted while the clock was not yet set after boot go to
  `unsynced_bytes` only; a clock stepped back keeps counting into the current day and period, unless the
  stored day or period starts more than a day ahead of the clock (a wrong step forward): then it moves back to
  the clock's day and period and keeps its counts. It lives on the
  data stick when it is mounted. Without the stick the counters are in memory only and start at 0 after every
  boot and restart (`usage_reset_at_boot: true` in `--status`); when the stick comes, they are added to the
  stick's file. They are never written to the router's flash: the stick folder is used only when `/mnt`,
  `nmb-data` and `nmb` open without a link, `nmb` lies on another device than `/mnt` and on vfat, and this is
  looked at again before each write.
- The daemon reads the speed keys of `/etc/nmb/nmb.conf` once at start (read only; the file and its folder
  must belong to root and not be writable by group or others): `[iperf]`, the `*_interval_min` and
  `daily_data_limit_mb` keys of `[speedtest]`, and `[data_cap]`. A missing file gives the defaults. No engine
  runs yet, so no row is written yet.

## The speed test commands (`--speedtest`, `--speedtest-cancel`)

Package M-04a (brief `docs/briefs/M-04a.md`). The daemon runs iPerf3 tests (M-09a's engine, the router's
limits: at most 4 streams and 15 s) against the servers of `/etc/nmb/nmb.conf`: `[iperf] target_host` and
`target_port`, then `extra_servers`, at most 8, each its own row; `parallel`, `duration`, `protocol`,
`auto_direction` and `bidir` make the plan (TCP download, upload or both; UDP and `bidir` are refused by the
engine as `plan_refused`). Without a server nothing runs and no row is written. A name is resolved over the
name servers of `/etc/resolv.conf` only in a build that links the resolver; the router build takes IP
literals and stores `dns_failed` for a name.

- **Schedule:** off until it is switched on; see "The schedule" below.
- **`--speedtest`** (as root): asks for a person's run. It is answered at once (the job's id) when the lock or a
  place in the queue is free: a test waits at most 600 s for a running one, at most 4 wait, a fifth is refused
  (`nmbd: speedtest_refused: busy`). The client then asks every second until the job ends, prints one JSON
  line per server (`id`, `engine`, `server_host`, `status`, `reason_code`, `down_bps`, `up_bps`, `stored`,
  `cpu_limited`, `counted_bytes`) and exits 0 only when every row is `ok`; otherwise one line on stderr,
  `nmbd: speedtest_error: ...` or `speedtest_skipped: ...`, and 1. No server: `nmbd: speedtest_refused:
  not_configured`, exit 1. A person's test is not held by a data cap; only a USB link without a decision in
  `[data_cap]` holds it (`metered_undecided`).
- **`--speedtest-cancel`** (as root): stops the running and the waiting tests; prints
  `{"state":"stopping","stopped":[<ids>]}` or `{"state":"idle","stopped":[]}`. A stopped run is stored as
  `skipped_busy` with `reason_code` `cancelled` and no measured value; its bytes are still counted.
- **Rows** (`--results`): one per server and run, `trigger` `schedule` or `manual`; `ok`; `error` with the
  engine's reason (`partial` keeps the measured direction); `skipped_busy` for a run that did not start or was
  stopped (`busy`, `cap_reached`, `daily_limit_reached`, `metered_undecided`, `data_count_failed`,
  `data_budget_reached`, `link_missing`, `cancelled`, `shutdown`, `cycle_deadline`, and the schedule's
  `line_down`, `line_losing`, `line_unknown`). A scheduled run whose
  server is busy or unreachable writes no row (the status shows it). `raw_json` holds the engine's record and
  a `runner` member with the link, its class and the bytes counted. Columns of packages not yet built (traffic
  gate, setup, bufferbloat grade, client address, line type, ISP name) are absent, never 0.
- **Data cap:** before each scheduled run, against `[data_cap]` (the link's decision and cap for the period,
  `by_type` `fwa` for a USB link) and `[speedtest] daily_data_limit_mb`; a scheduled run gets the bytes left
  as its budget, less the overshoot (streams x 256 KiB + 1 MiB) and a 10 % header factor. When a
  window of the usage counters is not known, a run a cap of that window governs is skipped
  (`data_count_failed`): the stick's `usage.json` refused, a clock the kernel does not yet call synchronised
  (`clock_unsynced`: the router has no clock of its own and boots with the time of its newest file), or
  counters in memory that began after the window began (their start is taken in synchronised time) (after nmbd starts without the stick, or after the stick went, until the
  stick is back or the next window begins); the status record says so (`usage_period_known`,
  `usage_day_known`, `usage_unknown_reason`). Metered links need a decision in `[data_cap]` before any
  test (`metered_undecided`): a USB tether or modem (by its driver; a USB Ethernet dongle of a known maker
  is wired), a mobile link (`3g-*`, `wwan*`), a PPP link other than PPPoE or PPPoA (`pppoe-*` and `pppoa-*`
  are wired and not metered; any other `ppp*` or PPP-type link may be a modem), and every link when
  `[isp] connection_type` is `fwa` or `satellite`. After each run the larger of the engine's
  bytes and the link's counter delta is added to the counters of the link of the default route.

## The schedule (scheduled speed tests, package M-04b)

Brief `docs/briefs/M-04b.md`. The daemon starts speed tests by itself only when the owner switched that on.
Nothing of the schedule is written to flash; its state is in memory and in the status record.

### Settings (`/etc/nmb/nmb.conf`)

| Key | Values | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `[iperf] automated_enabled` | `true`, `false` | `false` | The switch. A configured server alone starts no scheduled test. |
| `[iperf] target_host`, `target_port`, `extra_servers` | IP literals on the router | none | Without a server the state is `not_configured`. |
| `[speedtest] schedule_mode` | `scheduled`, `manual` | `scheduled` | `manual` switches the schedule off too. |
| `[speedtest] iperf3_interval_min` | 0 to 10080 | 60 | Minutes between scheduled tests; 0 means 60. |
| `[speedtest] schedule_quiet` | `HH:MM-HH:MM` or empty | empty | No scheduled test starts from the first time up to, not including, the second (the box's local time, UTC on the router; a window may pass midnight; the two times must differ). |
| `[speedtest] schedule_jitter_pct` | 0 to 50 | 10 | Each wait is lengthened by up to this share of the interval. |
| `[data_cap]`, `[speedtest] daily_data_limit_mb`, `[isp] connection_type` | see the speed test commands | | The caps of scheduled tests and the decision a metered link needs. |

A value of `automated_enabled`, `schedule_mode`, `iperf3_interval_min`, `schedule_quiet` or
`schedule_jitter_pct` that is not one of the listed forms (for example `schedule_quiet = 22-6`, or a jitter
of 60) is refused: the schedule does not run on a default in its place. The same holds for anything in the
file whose meaning the reader cannot know, because it may have been a schedule setting:

- a line anywhere in the file that the reader drops: bytes that are not UTF-8 (a Latin-1 no-break space or
  dash pasted into a value), a line over 64 KiB, a line without `=` or `:`, a header without its `]`, a
  setting before the first header;
- a header of `[iperf]`, `[speedtest]`, `[data_cap]` or `[isp]` in another spelling (`[Speedtest]`,
  `[ iperf ]`): section names are case sensitive, so its settings would not be read;
- a value in one of those sections that goes on over more lines (an indented line below a setting is taken
  as part of its value, also when it was meant as the next setting or header).

The status then shows `speed_sched_state: refused`, `speed_sched_reason: config_invalid`, the reader's code in
`speed_sched_issue`, the line in `speed_sched_line` and, for a refused value, the key in `speed_sched_key`,
until the file is corrected. A test started by a person is not held by this. An integer may carry a sign
(`+5`), as for every integer key of the file.

The file is read again at least every 5 minutes; no restart is needed. A test starts only on settings that
read the same at two evaluations in a row: when the file differs from the read before it (an edit, or a file
caught half-written, which may be a valid shorter file), nothing starts and it is read again 10 seconds later.

### Rules

- **Time.** Every wait is on the monotonic clock. A test is due one interval (plus jitter) after the start of
  the last job; a person's test that reached the server counts as that job too. A step of the wall clock moves
  no due time, starts no test and loses none. Two scheduled jobs never start closer than one interval.
- **Jitter.** For the n-th wait: the 64-bit FNV-1a hash of the boot id's first 8 hex digits and n (8 bytes,
  big-endian), modulo the largest jitter in whole seconds plus one. It is always added. It is not random and
  not secret: it only keeps boxes with the same settings, and one box from day to day, off a fixed phase.
- **After a start of nmbd** the first test is due one full interval after the start, so a daemon that restarts
  again and again starts no test. One exception: within 10 minutes of the boot, with a synchronised clock and
  a measured row on the data stick, the first wait is what is left of the interval since that row, at least
  10 minutes (or the interval, when that is shorter). This is judged at the start and, on a box whose clock is
  set only later (a router has no clock of its own), once more at the first evaluation that finds the clock
  synchronised while the boot is younger than 10 minutes and no test has started; the wait then counts from
  that moment.
- **The line.** A due test starts only while the outage engine's `line` is `up`. `down`, `losing` (every
  target inside a run of losses) and `unknown` hold it back; so does a daemon without the probe. This is a
  skip (`speed_skip_line_down` and so on), never a failed test, and it is looked at again before each
  server of a job.
- **One test at a time.** A person's test wins: a due test that finds one running or waiting is held back
  (`busy`); the schedule never waits in the queue.
- **Quiet window.** Inside the window no test starts (`quiet_window`). The window needs a wall clock: while the
  kernel does not call the clock synchronised, a box with a window starts no scheduled test at all
  (`clock_unsynced`); a box without a window runs on the interval alone.
- **Data cap and metered links.** As for every scheduled run (the speed test commands): never without a byte
  budget while a cap applies, `data_count_failed` when the usage is not known, and no scheduled test on a
  metered link until `[data_cap] decision_<class>` is `cap` (with a number) or `unlimited`.
- **Trying again.** A test that was held back is tried again every 5 minutes (every interval when that is
  shorter); `speed_sched_next_in_s` shows the time to that try. A job that reached no server (the line went
  down before its first server, a cap, a metered link without a decision, no route) is such a hold too: it
  is counted by its reason and tried again, and it is not the interval's test. A job that reached a server
  counts as the interval's test whatever came of it.
- **What is recorded.** Every held test is counted in the status. `line_down`, `line_losing`, `line_unknown` and
  `busy` also write a `skipped_busy` row with that `reason_code` and `trigger` `schedule`, at most one per
  reason and hour; a quiet window, an unsynced clock and the states `off`, `manual`, `not_configured` and
  `refused` write no row. One log line `speed_sched_hold` (with `reason`) is written when the reason changes.
- **The ping probe** keeps measuring while a test runs.

## What it changes

`--help` and `--version`: nothing. They open no file or socket, read no setting, write only to stdout and
stderr, and need no root. `--daemon`: the two files, the two crash files, `probe.txt` and the socket in the
run folder named above, the probe's minute files, the outage files and the result and usage files of the
results command's section on the data stick while it is mounted, and nothing else (the init script mounts the run folder's tmpfs
and sets `net.ipv4.ping_group_range` as above). It sends ICMP echo requests to its targets. `--status`,
`--results` and `--outages`: nothing.

## Example

```sh
nmbd --version
nmbd --status
nmbd --status --json
```

### The web page (package RT-WEB-1)

The router build carries a read-only web page for TCP port 8080, **off by default and closed until a login exists**
(owner, 2026-11-28). The port is opened only when `/etc/nmb/nmb.conf` says

```
[web]
enabled = true
```

**and** a login is configured. This build has no login yet (package S-01), so the port stays closed whatever the
file says: `enabled = true` gives one warning line (`web_refused_no_login`) and the record's `web` member says
`no_login`; without the line (or with any other value) it says `off`. In neither case does nmbd open a socket.

Once a login exists, the page is reachable from the LAN and from the home network on the WAN side: the package's
firewall include lets TCP 8080 in from the LAN bridge and, on the other sides, only from private sources (RFC 1918,
link-local, RFC 4193), and the server itself takes only peers with a private, link-local or loopback address and a
`Host` header that is an IP address or `localhost`. Open it by the unit's address, for example
`http://192.0.2.1:8080/` with the unit's own address in place of the example. Pages: `/` (line state, ping targets,
outages, last speed test, device), `/speed` (speed test rows, newest first), `/outages` and `/settings`. Of itself it
changes nothing on the unit; what a logged-in owner can do from it is in the next section. While it listens the status record carries `web` (`listening`, or the reason the port is not open; it is tried
again every 30 s), `web_conns` and `web_streams` (open connections and live streams), and, when not 0,
`web_peer_refused`, `web_busy`, `web_bad_request`, `web_accept_failed` and `web_panic`.

### Actions from the web page (package RT-WEB-2)

A logged-in owner can do two things from the page: start a speed test now (and stop the test the page started), and
change eight speed settings. Nothing else is writable from the page. **Run on the PC and under QEMU user mode only:**
no action has run under the seccomp filter on a mips kernel, in a guest or on the router.

Root's switch is one line of `/etc/nmb/nmb.conf`, read from root's file only and at every settings read (no restart):

```
[web]
enabled = true
actions = all
```

`actions` is `off` (the page only reads), `test` (start and stop tests) or `all` (also the settings). Without the line
it is `all` while `enabled = true`; any other word is `off` and one warning line (`web_actions_invalid`: one at the
start, and one for each later change of the file that has such a word). nmbd cannot write this file, so no session
can widen it. The file is looked at again at every request of the page, byte for byte: a change of it, also one that
keeps its size and its time stamp, holds at the next request, with no restart.

Every action of the page, reading the settings too, is one of at most 4 requests of its login session in any 10
seconds that get as far as the settings file, the stick or the test runner (32 of all sessions together: the login
keeps 8); the others are answered `rate_limited` with the time to wait, and only one is in work at a time (`busy`).
One session that asks without end takes nothing from another one's 4. With the actions closed every action answers `actions_off`, whatever
else would hold it back.

- **Start a test** (`/speed`, the button): one job of the runner, queued and waited for like `--speedtest`, with
  `trigger` `web` in its row. Unlike `--speedtest` it is held to the data caps (`[data_cap]`, `daily_data_limit_mb`)
  like a scheduled test. At most one test of the page at a time, at least 60 s after its end and between two starts,
  at most 6 in an hour. A start the runner refuses (no server set, its queue full) counts like one it takes: the next
  start waits 60 s. The stop cancels only tests the page started, never a scheduled one or one started over ssh, and
  is taken at most once in 5 s.
- **Settings** (`/settings`): the test server (an IP address; a name is refused from the page), its port, the test time
  (3 to 15 s), the streams (1 to 4), the direction, the schedule on or off, the interval (15 to 10080 minutes) and the
  daily data limit of the tests. A value outside its range is refused, never corrected, and one refused field
  refuses the whole change. Every change, and the removal of all of them, asks for the password again (it counts in
  the login's lockout like a login); at most one change in 10 s and 12 in an hour. A value equal to the one in force
  is no change: it is not stored and keeps following `nmb.conf`; a save of such values alone stores nothing and
  still counts as one of the 12.
- **Where the page's settings live:** not in `nmb.conf`. They are the file `web-settings.conf` in the data stick's
  folder (`/mnt/nmb-data/nmb`), at most 1,024 bytes, in the dialect of `nmb.conf`, sections `[iperf]` and `[speedtest]`
  only. A key in it replaces root's value of that key; every other key, `[web]` and `[data_cap]` are root's alone.
  nmbd writes nothing below `/etc` and nothing on flash: **without the data stick no setting can be changed from the
  page** (the page says so), and with the stick pulled root's values hold again at the next read. The file is read
  whole or not at all: an unknown key, a value out of range, a dropped or continued line, a link, a folder or a size
  over the limit makes nmbd ignore all of it (`web_settings: refused`).
- **Undo:** the page's "remove" button, or as root `rm /mnt/nmb-data/nmb/web-settings.conf`, or `actions = test`.
- **Applied without a restart:** the next test from the page or over ssh uses a saved value at once; the schedule at
  its next evaluation (5 minutes at most, and 10 s more after a change of the files).

Status record: `web_actions` (`off`, `test`, `all`) and `web_settings` (`off`, `no_stick`, `none`, `applied`,
`refused`), both as the last settings read said; when not 0, `web_settings_changes`, `web_tests_started` and
`web_action_refused`; `web_job_id` and `web_job_state` (`queued`, `running`, `done`) of the page's last test. Log
lines, one per accepted action: `web_settings_changed` (the names of the changed fields and their new values, but
never the server's address), `web_settings_reset`, `web_test_started`, `web_test_stopped`. The password and the
session are in no line and no record.

What a stolen session cookie can do: read the test server's address, start tests within the limits above, stop its
own tests, and use up the 6 starts an hour, so that the owner's own start from the page is told to wait (the
schedule and `nmbd --speedtest` are not held); it cannot take the owner's own share of requests. Wrong passwords
sent with it count as failed logins of its address. What a stolen password can do besides: aim the tests at another IP address and port, switch the schedule
on at 15 minutes or more, lift the daily limit of the tests. Neither can change `[data_cap]`, open the port wider or
write anything but that one file. The page speaks plain HTTP: every change sends the password over the network once
more.
