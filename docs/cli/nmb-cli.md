# nmb-cli

The box's command-line program (package GAPS-LAST). It mirrors the parts of Python's `nmb-cli`
that fit the native build: the status, a speed test and its results, the outages, the settings
and the report. General build (PC, Pi) only; installed with the component `cli`.

<!-- nmb-cli-help-begin -->
```text
Usage: nmb-cli [--web] [--json] <command> [argument]

Commands:
  status [--json]      the daemon's status
  speed run            ask the daemon for a speed test and wait for it (root)
  speed cancel         stop the running and waiting speed tests (root)
  speed results        the stored speed test rows
  outages              the stored outage rows
  config list [SECT]   the settings, or one section of them
  config get KEY       one setting
  config set KEY=VAL   change one setting (root)
  report               the measurement report (web API)
  version              the program's version
  help                 this text

As root the commands use nmbd's control socket and settings, as
nmbd --status, --speedtest, --results, --outages and --config-* do.
Any other user (or --web) reads through the web API on 127.0.0.1 with
the web login: the password is the first line of standard input, from
a pipe or a file, never a terminal. Changes are root's only.
Colour: NO_COLOR turns it off; NMB_CLI_COLORS picks an add-on scheme.

Exit status: 0 done, 1 refused or failed, 2 usage error.
```
<!-- nmb-cli-help-end -->

## How it reads and writes

- **Root** uses nmbd's own clients: the control socket in `/run/nmbd` for `status`, `speed run`,
  `speed cancel`, `speed results` and `outages` (the bodies of `nmbd --status`, `--speedtest`,
  `--speedtest-cancel`, `--results`, `--outages`), and the settings area of `nmbd --config-*` for
  `config`. The same seccomp filter as nmbd is installed first.
- **Any other user**, and root with `--web`, reads through the web API on `127.0.0.1:8080` with
  the web login (user `admin`). The password is the first line of standard input from a pipe or a
  file; a terminal is refused (it would echo). It is never an argument, a variable, an address or
  a log line. The session is ended after the read. A login whose password must be changed first
  is refused. No proxy is used and no redirect followed.
- `speed run`, `speed cancel` and `config set` are root's only; for another user they are
  refused before anything is sent.
- `report` prints the measurement report (`/api/report/dossier`) as it comes.

Colour: as `nmbd --status` (internal/addons/termcolor): plain unless a terminal and a scheme
chosen with `NMB_CLI_COLORS`; `NO_COLOR`, `TERM=dumb` and `--json` always win.

## Exit codes

| Code | Meaning |
| :--- | :--- |
| 0 | done |
| 1 | refused or failed (one line on stderr: `nmb-cli: <command>: refused: <reason>`) |
| 2 | usage error |

## Example

```sh
sudo nmb-cli status
nmb-cli config get speedtest_interval < ~/.nmb-web-password
```
