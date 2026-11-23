# nmbd

The native NetworkMeasureBox program. It prints its usage and its build information; the router build
(TP-Link TL-WR1043ND v1, packages RT-1043b1 and RT-1043b2) also has the router daemon, `--daemon`, and the
command that asks it for its status, `--status`; the daemon pings and writes minute summaries (package M-01).
**QEMU only, not run on the router:** the daemon and the status
command have run in tests on the PC and under QEMU user mode (linux/mips, big-endian), where the seccomp filter
cannot be installed; they have not run under their filter on any mips kernel, in a guest or on a device.

## Usage

The block below is the exact output of `nmbd --help`. The test `TestHelpMatchesReference` in `cmd/nmbd`
compares the two byte for byte, so this entry and the program cannot disagree.

<!-- nmbd-help-begin -->
```text
Usage: nmbd --help | --version | --daemon | --status [--json]

nmbd is the native NetworkMeasureBox program. --help and --version change
nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --daemon     router build only: run as the router daemon (started by the
               init script, not by hand). It pings its targets every 500 ms
               and writes minute summaries. It writes log lines to standard
               output, its run markers, minute file and control socket below
               the run folder, and minute files on the USB data stick when
               it is mounted; it refuses to start without its seccomp
               filter. It takes no other option.
  --status     router build only, as root: ask the running daemon for its
               status record and print it, one "key: value" line each. It
               writes nothing else and refuses to run without the seccomp
               filter. It takes no other option but --json.
  --json       with --status: print the answer as one JSON object

Exit status: 0 for --help, --version, a daemon stopped by SIGTERM, SIGINT
or SIGQUIT, and --status when the daemon answered with a fresh record in
the state ok; 2 for any other use; 1 when the output cannot be written,
the build information is missing, the daemon cannot start (no seccomp
filter, run folder refused, another instance running), or --status found
no daemon, a record that is not fresh, or a state other than ok; 70 after
a panic.
```
<!-- nmbd-help-end -->

## Options

| Option | Does | Output | Exit code |
| :--- | :--- | :--- | :--- |
| `-h`, `--help` | prints the usage above | stdout | 0 |
| `--version` | prints the build information, one `key: value` line each | stdout | 0 |
| `--daemon` (router build) | runs the router daemon until SIGTERM, SIGINT or SIGQUIT; see below | log lines on stdout | 0 after a clean stop, 1 when it cannot start, 70 after a panic |
| `--daemon` (every other build) | prints "--daemon is not available in this build" and the usage | stderr | 2 |
| `--status` (router build) | asks the running daemon for its status record and prints it as `key: value` lines; see below | the answer on stdout, a code on stderr when the daemon could not be asked | 0 for a fresh record in the state `ok`, 1 for every other outcome, 70 after a panic |
| `--status --json` (router build) | the same answer as one JSON object | stdout, stderr | as `--status` |
| `--status` (every other build) | prints "--status is not available in this build" and the usage | stderr | 2 |
| none, an unknown option, an extra argument, `--daemon` with another option, `--status` with another option than `--json`, `--json` without `--status` | prints the reason and the usage | stderr | 2 |

The standard Go flag syntax applies, so `-help` and `-version` are accepted as well. When `--help` and
`--version` are both given, the usage is printed.

`--version` prints these keys in this order: `version`, `module`, `go`, `os`, `arch`, `goarm` (arm only),
`gomips` (mips and mipsle only), `cgo`, `revision`, `commit-time`, `modified`. The values are what the Go
toolchain recorded in the binary; a value it did not record is printed as `not recorded`. No version number is
invented: the version is the one Go stamps from the git state of the build.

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
  are blocked and whatever the clients of the control socket do: the status says `stopping`, the run marker is
  written, the socket's server is closed (waited for for half a second at most), then the stop line is waited
  for for half a second at most.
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
  for 15 seconds. Only two users may ask: `nmb` itself and root. The user comes from the kernel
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
  ENODEV, EADDRNOTAVAIL: no route, link down; counted as lost like a timeout, because the line cannot be used,
  and counted apart so that it reads as "nothing left the box"); not measured (a fault of the probe or the box:
  any other send error such as EPERM, ENOBUFS, EAGAIN, no socket, or a request in flight when its socket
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
  (1.5 s at most) and the minute that is over is written; the minute still open is not. The first minute after
  a start is short.
- Log lines of the probe: `probe_start`, `probe_socket_open` (with `stamps`: `new`, `old` or `none`, and the
  receive buffer), `probe_unavailable` (with `reason`), `probe_send_failed` (with `errno`, once per new errno
  code of a failed send), `probe_not_measuring` (with `reason`: the errno code or `no_samples`) and
  `probe_measuring`, `probe_first_minute` (once per start), `probe_store` (when the place of the minute files
  changes). There is no line per minute.
- Status details of the probe (after the daemon's own): `probe` (`ok`, the reason there is no socket, or
  `not_measuring`: the socket is open but no request became a sample since the last 5-second tick; the state
  is then `degraded` with the error `probe_not_measuring`, as it is with `probe_unavailable` without a
  socket), `probe_stamps`, `probe_targets`, `probe_minutes` (finished since the start), `probe_minute` (the
  start of the latest finished minute, RFC 3339 UTC); per target `probe_<n>` (its latest minute:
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
  `lost` = `sent` is one in which nothing left the box (no route, link down). Examples:
  `1795168860 1.1.1.1 120 0 0 0 0 0 8123 9001 15000 11000 230 410`; a router without a route:
  `1795168860 1.1.1.1 120 120 0 120 0 0 - - - - - -`. Lines are in the order the minutes finished. Format 1
  (header `#nmb-probe-minutes/1`, written by 78c4e75 to 0cf5d8c) had ten fields, without the four counts after
  `lost`. A later format gets a new header; this one does not change.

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
  `clock_synced`, `log_write_errors`, `revision`, `commit_time`. A value the daemon does not know is left
  out, never printed as 0 (`mem_limit_bytes` and `gc_percent` when the limit is switched off, `clock_synced`
  when the kernel cannot be asked, `revision` and `commit_time` when the build did not record them). The
  details are as of the daemon's last 15-second renewal, so `uptime_s` moves in steps of 15.
- `--json`: one line, `{"known": true, "record": {...}}` with the record of the daemon (`format`,
  `component`, `state`, `seq`, `as_of_ts`, `as_of_mono`, `boot`, `max_age_ms`, `level`, `last_restart`,
  `errors`, `details`), or `{"known": false, "reason": "<code>"}`. A record that is not fresh is not printed.
- Nothing of the daemon's answer is printed as it came: every text is masked like a log line, every byte
  that is not printable ASCII is printed as `?`, a value longer than 128 bytes is cut and ends in `[cut]`,
  and of the details at most 64 members are printed, each a text, a whole number or `true`/`false`; what
  was left out is counted in `details_dropped`. A daemon that was taken over cannot write an escape sequence
  into the terminal.
- When the daemon could not be asked, stdout still has `daemon: unknown` and `reason: no_answer`, and stderr
  one line with the code of what stood in the way: `nmbd: run_dir_refused: RUN/nmbd <reason>` (the folder is
  missing or not what it must be), `nmbd: status_unreachable: unavailable` (no socket, or nobody listens),
  `nmbd: status_unreachable: refused peer_mismatch` (the socket is not `nmb`'s, or not a socket),
  `nmbd: status_unreachable: busy`. `nmbd: output_failed` when the answer could not be written.
- Exit code: 0 when the record is fresh and the state is `ok`; 1 for every other outcome; 2 for a usage
  error; 70 after a panic (stderr: `nmbd: panic`).

## What it changes

`--help` and `--version`: nothing. They open no file or socket, read no setting, write only to stdout and
stderr, and need no root. `--daemon`: the two files, the two crash files, `probe.txt` and the socket in the
run folder named above, the minute files on a mounted USB data stick, and nothing else (the init script mounts
the run folder's tmpfs and sets `net.ipv4.ping_group_range` as above). It sends ICMP echo requests to its
targets. `--status`: nothing.

## Example

```sh
nmbd --version
nmbd --status
nmbd --status --json
```
