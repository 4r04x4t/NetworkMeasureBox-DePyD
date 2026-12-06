# nmb-cli(1)

## Name

nmb-cli - the box's command-line program (packages GAPS-LAST and CLI-2)

## Synopsis

<!-- nmb-cli-help-begin -->
```text
Usage: nmb-cli [--web] [--json] <command> [argument] [options]

Commands:
  status               the daemon's status
  speed run            ask the daemon for a speed test and wait for it (root)
  speed cancel         stop the running and waiting speed tests (root)
  speed results        the stored speed test rows
  latest [ENGINE]      the newest result of every engine, or of one
  outages              the stored outage rows
  config list [SECT]   the settings, or one section of them
  config get KEY       one setting
  config set KEY=VAL   change one setting (root)
  report               the measurement report (web API)
  llm [fresh]          AI summary (Markdown); fresh runs MTR, PMTU, STUN, DNS
  logs [SERVICE]       log lines, newest last (-n N, --level L, --grep TEXT)
  show SCREEN          the data of one screen as JSON
  api PATH             GET one allow-listed /api path as JSON
  run ACTION [K=V]     run one action (root; --yes where asked)
  update [--apply --yes] check for a release, or install it (root)
  selftest list        the guided scenarios and their preflight (root)
  selftest plan NAME   dry run of router, pppoe or auto (root)
  selftest start NAME  run a scenario; restored within 45 min (root)
  selftest status      the step, its instruction, the results (root)
  selftest answer A    answer the step: done, failed or skip (root)
  selftest abort       stop; the settings are put back (root)
  selftest watchdog    arm and disarm the restore, no change (root)
  terms list           each engine's terms state and link (root)
  terms show ENGINE    the terms of ookla, rtr or ooni (root)
  terms accept ENGINE  show the terms, accept by typing yes (root, terminal)
  terms withdraw ENGINE withdraw the acceptance (root)
  donate               the project's donation addresses
  menu                 a numbered menu of these commands (terminal)
  version              the program's version
  help                 this text

--json works on every read. As root the commands use nmbd's control
socket and settings, as nmbd --status, --speedtest, --results,
--outages, --update-* and --config-* do; config with --json, latest,
report, logs, show and api read through the web API.
Any other user (or --web) reads through the web API on 127.0.0.1 with
the web login: the password is the first line of standard input, from
a pipe or a file, never a terminal (the menu asks it without echo).
Changes are root's only.
Colour: NO_COLOR turns it off; NMB_CLI_COLORS picks an add-on scheme.

Exit status: 0 done, 1 refused or failed, 2 usage error.
```
<!-- nmb-cli-help-end -->

`selftest` runs the guided scenarios (router, pppoe, auto; brief P-17) inside nmbd, apart from
the SSH session: the one network change is a timed change of nmb-netd that it restores after
45 minutes whatever happens; the runner restores it itself at the end, on abort or on an error.
`plan` and `list` change nothing; `watchdog` arms and disarms the restore with the running values.

## Description

`nmb-cli` mirrors Python's `nmb-cli` (`nmb/tui/cli.py`) where it fits the native build. General
build (PC, Pi) only; installed with the component `cli`. Python's program was also called
`nmb-cli` (there was no `nmb` command), so no other name is installed. The texts are English,
as `nmbd --help`'s.

## How it reads and writes

- **Root** uses nmbd's own clients: the control socket in `/run/nmbd` for `status`, `speed run`,
  `speed cancel`, `speed results`, `outages` and `update` (the bodies of `nmbd --status`,
  `--speedtest`, `--speedtest-cancel`, `--results`, `--outages`, `--update-check` and
  `--update-apply --yes`), and the settings area of `nmbd --config-*` for `config`. The same
  seccomp filter as nmbd is installed first.
- **Any other user**, and root with `--web`, reads through the web API on `127.0.0.1:8080` with
  the web login (user `admin`). The password is the first line of standard input from a pipe or a
  file; a terminal is refused (it would echo). It is never an argument, a variable, an address or
  a log line. The session is ended after the read. A login whose password must be changed first
  is refused. No proxy is used and no redirect followed.
- `latest`, `report`, `logs`, `show`, `api`, and `config list|get --json` always read through the
  web API, root included (the settings area prints text only).
- `speed run`, `speed cancel`, `config set`, `run` and `update --apply` are root's only; for another
  user they are refused before anything is sent.

## Commands

| Command | Reads | Notes |
| :--- | :--- | :--- |
| `status` | socket / `/api/status` | |
| `speed results`, `outages` | socket / `/api/speed/results`, `/api/outages` | JSON rows |
| `latest [ENGINE]` | `/api/speed/results?status=ok&limit=200` | newest ok row per engine (`ookla`, `cloudflare`, `fastcom`, `librespeed`, `rtr`, `iperf3`); an engine without a row is `null` / "no result yet", never 0 |
| `config list [SECT]`, `config get KEY` | settings area / `/api/config` | |
| `report` | `/api/report/dossier` | printed as it comes; `--json` wraps it as `{"report": "..."}` |
| `logs [SERVICE]` | `/api/dev/logs?component=&level=&q=` | the web's scrubbed log rings of every service; `-n` 1..10000 (default 200) newest lines, oldest first; `--level` all, trace, debug, info, warn (or warning), error; `--grep` 1..128 bytes without control characters. Services that did not answer go to stderr (`unavailable` in JSON) |
| `show SCREEN` | fixed addresses | `home`, `speed`, `outages`, `events`, `settings`, `network`, `components`, `box`, `update`, `logs`, `iperf`; prints `{address: answer}` |
| `api PATH` | one GET | only the addresses of `show` and `/api/dev/log-levels`, `/api/config/keys`, `/api/system/updates`, `/api/report/dossier`, exactly (no query, no host, no other method). Python's `api` took any method and path; the native one is a read only |
| `run ACTION [K=V] [--yes]` | root | `speed.run`, `speed.cancel`, `update.check`, `update.apply` (needs `--yes`), `config.set KEY=VALUE`: each the same body as its own command |
| `update [--apply --yes]` | root: `nmbd --update-check` / `--update-apply`; others: `/api/update` | a user sees the last check's state; only root fetches. `--apply` needs `--yes` |
| `terms list` | root: the terms records in nmbd's state folder | each engine with terms (`ookla`, `rtr`, `ooni`): `not_accepted`, `accepted`, `installed` or `running`, and where its terms are |
| `terms show ENGINE` | root; RTR's control service for `rtr` | NMB's summary of the terms with their links; for RTR the current terms version and link |
| `terms accept ENGINE` | root, a terminal | prints the terms, then accepts only when the owner types `yes`; `--yes` and a pipe are refused. Writes the same record as the web terms page (so both always agree); for Ookla it then installs the pinned program when it is missing (as `nmbd --ookla-install`), for OONI its runner fetches the program. The daemon logs `cli_<engine>_accept` |
| `terms withdraw ENGINE` | root | removes the record (Ookla also its program, as `nmbd --ookla-withdraw`); the daemon logs `cli_<engine>_withdraw` |
| `donate` | none | the addresses of `internal/donate` (checksums tested) |
| `menu` | none | a numbered text menu of the commands (no full-screen TUI); only when standard input is a terminal. A web read there asks the web password once without echo and keeps it in memory for the session. `menu --json` lists the entries |
| `version`, `help` | none | |

Every read takes `--json`; a change refuses it. Server texts printed as text (server names, log
lines) have their control characters replaced, so a stored value cannot drive the terminal.

Colour: as `nmbd --status` (internal/addons/termcolor): plain unless a terminal and a scheme
chosen with `NMB_CLI_COLORS`; `NO_COLOR`, `TERM=dumb` and `--json` always win.

## Exit codes

| Code | Meaning |
| :--- | :--- |
| 0 | done |
| 1 | refused or failed (one line on stderr: `nmb-cli: <command>: refused: <reason>`) |
| 2 | usage error (unknown command, option, engine, screen, action or address; a missing `--yes`) |

## Files

- `/usr/share/bash-completion/completions/nmb-cli`: bash completion (`packaging/completion/nmb-cli.bash`).

## Examples

```sh
sudo nmb-cli status
sudo nmb-cli update --apply --yes
nmb-cli config get speedtest_interval < ~/.nmb-web-password
nmb-cli latest ookla --json < ~/.nmb-web-password
nmb-cli logs nmbd -n 50 --level warn < ~/.nmb-web-password
nmb-cli menu
```
