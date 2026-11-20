# nmbd

The native NetworkMeasureBox program. It prints its usage and its build information; the router build
(TP-Link TL-WR1043ND v1, package RT-1043b1) also has the router daemon, `--daemon`. The daemon has run under
QEMU user mode tests only; it has not run on a router.

## Usage

The block below is the exact output of `nmbd --help`. The test `TestHelpMatchesReference` in `cmd/nmbd`
compares the two byte for byte, so this entry and the program cannot disagree.

<!-- nmbd-help-begin -->
```text
Usage: nmbd --help | --version | --daemon

nmbd is the native NetworkMeasureBox program. This build has no measuring
yet. --help and --version change nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --daemon     router build only: run as the router daemon (started by the
               init script, not by hand). It writes log lines to standard
               output and its run markers below the run folder, and it
               refuses to start without its seccomp filter. It takes no
               other option.

Exit status: 0 for --help, --version and a daemon stopped by SIGTERM,
SIGINT or SIGQUIT; 2 for any other use; 1 when the output cannot be
written, the build information is missing, or the daemon cannot start (no
seccomp filter, run folder refused, another instance running); 70 after a
panic.
```
<!-- nmbd-help-end -->

## Options

| Option | Does | Output | Exit code |
| :--- | :--- | :--- | :--- |
| `-h`, `--help` | prints the usage above | stdout | 0 |
| `--version` | prints the build information, one `key: value` line each | stdout | 0 |
| `--daemon` (router build) | runs the router daemon until SIGTERM, SIGINT or SIGQUIT; see below | log lines on stdout | 0 after a clean stop, 1 when it cannot start, 70 after a panic |
| `--daemon` (every other build) | prints "--daemon is not available in this build" and the usage | stderr | 2 |
| none, an unknown option, an extra argument, `--daemon` with another option | prints the reason and the usage | stderr | 2 |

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
  0755 and `/tmp/nmb/nmbd` owned by `nmb` with mode 0750. A folder that is missing, a link, or has another owner
  or mode is refused (`nmbd: run_dir_refused: ...`, exit code 1); nothing is made elsewhere. A second instance
  exits with `nmbd: already_running`, exit code 1.
- It writes two files there, each at most 1 KiB: `run.json` (start and clean stop of this run) and
  `starts.json` (starts in this boot, how many earlier runs did not stop cleanly, and which start counted
  last). Nothing is written to flash.
- Log lines go to stdout, one JSON object per line (at most 512 bytes), UTC, with secrets masked; procd sends
  them to the system log. Events: `component_start` (with `reason`: `clean` or `unknown`), `sandbox_state`,
  `signal_ignored`, `run_write_failed`, `log_dropped`, `component_stop`, `panic`. At most 30 lines are written
  in any 60 seconds, and the daemon never waits for stdout: lines over the cap, and lines made while stdout
  takes nothing, are dropped, counted, and named in one `log_dropped` line (or in the stop line) afterwards.
  A line equal to one written less than 60 seconds ago is not written and not dropped: it is counted, and the
  next written line of that kind carries the count as `repeated`.
- SIGTERM, SIGINT and SIGQUIT stop it cleanly (exit code 0) within 2 seconds, also while stdout and stderr
  are blocked: the run marker is written first, then the stop line is waited for for half a second at most.
  SIGHUP is logged and ignored. No line on stderr is waited for longer than half a second either, so a
  refused start and a panic end the process within about a second whatever the two pipes do; a line that
  could not be written in that time is lost.
- A panic is one line and exit code 70: the `panic` log line with the masked text, or, when no log line can
  be written, `nmbd: panic` on stderr. Of the panic's text at most the first 4096 bytes are read and at most
  160 bytes written; a longer text keeps only its complete lines within those 4096 bytes (a first line longer
  than that gives `panic text withheld: its first line is longer than the bound`), and the line then names
  the text's length as `text_bytes`. A fatal error of the Go runtime itself (out of memory, a deadlock)
  is printed by the runtime to stderr without masking: its fixed text and the stack with function names and
  argument words, no log text.
- Not in this build yet: measuring, the status command (`--status`, package RT-1043b2), the boot id in the
  markers and lines (without it the restart reason is always `unknown`, and `starts` and `unclean` are left
  out of the start line and of `starts.json`: nothing is counted that cannot be counted), the clock-sync
  state (lines carry `"clock":"unsynced"`).

## What it changes

`--help` and `--version`: nothing. They open no file or socket, read no setting, write only to stdout and
stderr, and need no root. `--daemon`: the two files in the run folder named above, and nothing else.

## Example

```sh
nmbd --version
```
