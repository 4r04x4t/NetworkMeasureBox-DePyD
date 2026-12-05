# nmb-bot

The Telegram bot of the NetworkMeasureBox router build (TP-Link TL-WR1043ND v1; package RT-BOT-1, step a,
brief `docs/briefs/RT-BOT-1.md`). It is a program of its own beside `nmbd`, with its own user (`nmbbot`, uid
373). **What it does:** it sends a message to the listed Telegram chats when the line went down, when it is
back (with both times and the length), and when a speed test finished. **What it does not do:** it takes no
command from Telegram (that is step b, not built), listens on no port, writes no file but its secret file,
and cannot change a setting, the firewall or anything of `nmbd`. `nmbd` links no TLS and nothing of the bot.

**Never ran on a router, and never talked to Telegram.** Every test runs against a fake Telegram and a fake
`nmbd` on the PC and under QEMU user mode (linux/mips, big-endian), where the seccomp filter cannot be
installed and no process is root. The privilege drop ran with two real users in a user namespace on the PC.
The real `api.telegram.org` was not contacted by any test or tool, no token exists here, and the memory and
CPU figures of the brief (section 10, B-M1 to B-M4) are not measured. Until the owner has stored a token and
`--check` reached the owner's account, Telegram is not called working.

## Usage

The block below is the exact output of `nmb-bot --help`. The test `TestHelpMatchesReference` in `cmd/nmb-bot`
compares the two byte for byte, so this entry and the program cannot disagree.

<!-- nmb-bot-help-begin -->
```text
Usage: nmb-bot --help | --version | --daemon | --set-secret | --clear-secret
               | --pair | --check

nmb-bot is the Telegram bot of the NetworkMeasureBox router build: it sends
a message when the line went down, when it is back, and when a speed test
finished. It takes no command from Telegram and listens on nothing.
--help and --version change nothing and need no root. Every other option
is of the router build only, needs root and takes no other option and no
value.

Options:
  -h, --help      print this text and exit
  --version       print the build information and exit
  --daemon        run as the bot (started by the init script, not by hand).
                  Without "[telegram] enabled = true" in the settings it does
                  nothing and exits. It reads /etc/nmb/bot-secret as root,
                  then becomes user nmbbot for good and installs its
                  seccomp filter before it opens a socket. Every 15 s it
                  asks nmbd for its status record; it sends only while
                  the clock is set, the line is not down and no speed test
                  runs. It writes log lines to standard output.
  --set-secret    read the secret file's lines from standard input and
                  store them in /etc/nmb/bot-secret (root:root, 0600).
                  Never an argument, never a terminal: pipe them. Lines:
                    token = <the bot's token>
                    chat_ids = <id>[,<id>...]   (1 to 4; see --pair)
                    language = en|hu|de|fr|uk|es|it|pt|pt_br|ro|zh
                    name = <what messages call the box, 1 to 24 letters,
                            digits, spaces, "-" and "_">
                    notify_speed = all|failed|none
                  Only token is required to store the file; the bot runs
                  once chat_ids is there too. It prints "bot-secret: set";
                  the bot reads the file at its next start.
  --clear-secret  remove /etc/nmb/bot-secret
  --pair          with the stored token, ask Telegram once who wrote to the
                  bot in a private chat and print "id <number> seen <n> s
                  ago" for each, and nothing else of any message. It
                  stores nothing. Write to the bot from the phone first.
  --check         send one fixed test message to each listed id and print
                  "sent <n> of <m>"

Exit status: 0 for --help, --version, a bot stopped by SIGTERM or SIGINT,
a bot that is switched off or has no usable secret file (one log line says
why), --set-secret and --clear-secret when the file was written or removed,
--pair when Telegram answered, --check when every listed id took the
message; 2 for any other use; 1 when the output cannot be written, a
command was refused (its reason code on stderr), the bot could not give up
root or install its filter, or --check did not reach every id; 70 after a
panic.
```
<!-- nmb-bot-help-end -->

## Options

| Option | Does | Output | Exit code |
| :--- | :--- | :--- | :--- |
| `-h`, `--help` | prints the usage above | stdout | 0 |
| `--version` | prints the build information, one `key: value` line each, as `nmbd --version` | stdout | 0 |
| `--daemon` | runs the bot until SIGTERM, SIGINT or SIGQUIT; see below | log lines on stdout | 0 after a stop, when switched off, or without a usable secret file; 1 when it cannot lock itself down; 70 after a panic |
| `--set-secret` | reads the secret file's lines from standard input and stores them | `bot-secret: set` and a hint on stdout; `nmb-bot: set-secret: refused: <code>` on stderr | 0, or 1 |
| `--clear-secret` | removes the secret file | `bot-secret: cleared` | 0, or 1 |
| `--pair` | asks Telegram once who wrote to the bot; prints ids, stores nothing | `id <number> seen <n> s ago` lines on stdout; `nmb-bot: pair: refused: <code>` on stderr | 0, or 1 |
| `--check` | sends the fixed test message to each listed id | `sent <n> of <m>` on stdout; `nmb-bot: check: <code>` on stderr for a failed request | 0 when every id took it, else 1 |
| `--check-token` (general build) | reads `token = <token>` from standard input and asks Telegram's getMe once; stores nothing | `token ok` or `token refused` on stdout; `nmb-bot: check-token: <code>` on stderr when Telegram was not reached | 0 for ok, else 1 |
| `--pair-code` (general build) | reads `code = <code>` from standard input; asks Telegram once for the waiting messages and confirms none | `id <n> seen <s> s ago` for each private sender of exactly that code | 0, or 1 |
| `--pair` or `--check` in the general build (PC, Pi) | prints "`<option>` is not available in this build" | stderr | 2 |
| none, an unknown option, more than one argument, a value after an option | prints one fixed line and the usage. **No argument is echoed**: an argument that is no option may be a token typed by mistake | stderr | 2 |

There is no option that takes a value, and the program reads no environment variable: `NMB_TELEGRAM_TOKEN`
(which the Python bot read) and `--token` have no effect here, and a token on the command line is a usage
error that stores nothing.

## Setting it up (the owner, over ssh, as root)

1. Make the bot with Telegram's BotFather on the phone. The token is typed into the router's ssh session only,
   never into a chat, a file of the repository or a command line:

   ```sh
   read -rs T && printf 'token = %s\n' "$T" | nmb-bot --set-secret; unset T
   ```

2. Write any message to the bot from the phone, then ask who wrote: `nmb-bot --pair` prints
   `id <number> seen <n> s ago`. `--pair` confirms no update at Telegram, so running it again shows the same.
3. Store the token again with the id (the file is replaced as a whole):

   ```sh
   read -rs T && printf 'token = %s\nchat_ids = %s\nlanguage = en\nname = Home\n' "$T" 123456789 | nmb-bot --set-secret; unset T
   ```

4. `nmb-bot --check` sends one test message to each listed id.
5. Switch the bot on in `/etc/nmb/nmb.conf` (`[telegram]`, `enabled = true`) and start it:
   `/etc/init.d/nmb-bot restart`. A changed secret file or switch takes effect at the next start only.

## The secret file

`/etc/nmb/bot-secret`, root:root, mode 0600, at most 512 bytes, kept by sysupgrade. Lines `key = value`, each
key at most once, no comment lines:

| Key | Value | Default |
| :--- | :--- | :--- |
| `token` | the bot's token: 1 to 20 digits, a colon, 30 to 64 of `A-Z a-z 0-9 _ -` | required |
| `chat_ids` | 1 to 4 chat ids parted by commas, each 1 to 2^53-1 (private chats only) | none: the bot does not run, `--pair` does |
| `language` | `en`, `hu`, `de`, `fr`, `uk`, `es`, `it`, `pt`, `pt_br`, `ro`, `zh` | `en` |
| `name` | what messages call the box: 1 to 24 letters, digits, spaces, `-`, `_` | `NMB` |
| `notify_speed` | `all` (every finished speed test), `failed`, `none` | `all` |
| `commands` | `false` only. Commands are step b and not in this program; `true` is refused | `false` |

The file is refused, with a reason code and never a value of it, when it is missing (`missing`), a link, a
FIFO or a file with a second name (`not_regular`), not root's (`wrong_owner`), readable or writable by group
or others (`mode`), over 512 bytes (`oversized`), or holds a line that is not `key = value` (`bad_line`), an
unknown key (`unknown_key`), a key twice (`duplicate_key`) or a value outside its form (`bad_token`,
`bad_chat_ids`, `bad_language`, `bad_name`, `bad_notify_speed`, `bad_commands`); `no_token` and `no_chat_ids`
say what is missing. The folder `/etc/nmb` must be root's and not writable by group or others.

**The token and the chat ids are not settings of `nmb.conf` on the router.** `nmb.conf` is readable by `nmbd`'s
user, who serves the web page. Of `[telegram]` only `enabled` is read from it. If `token` or
`allowed_chat_ids` stand there, the bot writes one `bot_secret_in_conf` warning and never reads their values.

The token is held in memory behind a type that prints as `[REDACTED_SECRET]`. Its bytes are read in one
function, which writes the request line (Telegram's API carries the token in the URL path, inside the TLS
connection only) and clears its buffer. It is in no log line, no status record, no argument, no environment
variable and no error text.

## What the daemon does

- **Start, as root.** It reads `[telegram] enabled` of `/etc/nmb/nmb.conf`, the secret file and, when it is
  there, `/etc/nmb/bot-roots.pem` (root's, at most 16 KiB): three root-owned files with fixed paths and
  nothing else. Switched off: it exits 0 without a line. Switched on without a usable secret file: one
  `bot_refused_no_secret` line with the reason code, exit 0 (procd's respawn limit then leaves it stopped).
- **Lock.** It raises its `oom_score_adj` to 900 (it is killed before `nmbd` when memory runs out), sets its
  one supplementary group (372, `nmb`: needed to reach `nmbd`'s socket), its gid and its uid (373), and then
  checks: the ids are what was set, root cannot be had back, no capability is left. Then it sets
  `no_new_privs`, installs the seccomp filter (`nmbd`'s own filter spec) on every thread, and checks what the
  kernel says (`NoNewPrivs: 1`, `Seccomp: 2`). Any step failing: one `bot_start_failed` line, exit 1. Only
  after this is a socket opened; the dial function asks both proofs again before every connection.
- **Every 15 seconds** it asks `nmbd` for its status record over the control socket (`status.get`, the only
  verb `nmbd` answers for uid 373), the way `nmbd --status` does: checked folders, the socket must be `nmb`'s,
  the server's uid must be 372, the record must be fresh and of this boot. Without such a record nothing is
  concluded and nothing is sent.
- **Events.** An outage start (`outage_current` appears with a start not seen before), an outage end
  (`outage_last` shows a start whose end was not told), a speed result (`speed_last_seq` changed when `nmbd`
  has that member; until then, any change of the result's time, status, reason and rates, so two equal results
  in a row cannot be told apart). The first record after the bot's start is a baseline: nothing of it is
  told, except an outage that is open then. After a restart of `nmbd` nothing is told twice. A scheduled test
  that was only held back (`not_run`, a skip) is never told.
- **Sending.** One event at a time, to each listed chat, only while the record says the clock is set (the
  certificate's dates need it), the line is not `down`, and no speed test runs. At least 3 s between two
  messages of one chat; for all chats a bucket of 10 messages that gets one more every 6 minutes (20 in a
  first hour, 10 an hour after that). After a failed request the next waits 2 s, then 1.5 times as long each
  time up to 60 s, or as long as Telegram's `retry_after` says when that is longer; a success resets it. After
  a 401 (the token is wrong or revoked) it asks once an hour only. A message is not lost by a failure: it
  waits.
- **Waiting.** At most 16 events wait, in memory only (a restart of the bot or a reboot loses them). While the
  line is down the start of the outage waits; when its end arrives before it was sent, the two become one
  message. A newer speed result replaces an older waiting one. When more than 3 outage ends wait for the
  bucket they become one message with their count. When the queue is full the oldest event is dropped, and an
  event that waited 24 hours is dropped; both are counted in a log line.
- **The connection.** TLS 1.2 or newer to `api.telegram.org`, port 443, and nowhere else. The certificate is
  checked against one pinned root built into the program ("Go Daddy Root Certificate Authority - G2", SHA-256
  `45140b32...198eda`), the name is checked, and no option switches a check off. No redirect is followed, no
  proxy variable is read, plain HTTP is never spoken. If Telegram changes its CA the bot says `tls_untrusted`
  and stays silent; `/etc/nmb/bot-roots.pem` (1 to 4 CA certificates in PEM) then replaces the built-in root
  without a new build. One connection at most, one request at a time, each step bounded by 10 s; it is closed
  after 30 s without a request.
- **Stop.** SIGTERM, SIGINT and SIGQUIT cut the open request and end the bot with exit 0; the waiting events
  are forgotten. SIGHUP is ignored.

## Messages

Plain text (no parse mode: no markup in a message is read by Telegram), link previews off, at most 1,024
bytes. Times are UTC and say so. English texts (`{name}` is the secret file's `name`):

| Event | Text |
| :--- | :--- |
| outage start | `{name}: line down since 2026-11-30 12:00:00 UTC (no test target answered).` |
| outage end | `{name}: line was down 2026-11-30 12:00:00 to 2026-11-30 12:09:30 UTC, 9 min 30 s (no test target answered).` |
| several ends | `{name}: 5 outages between 2026-11-30 12:00:00 and 2026-11-30 12:40:00 UTC, 7 min 10 s down in all.` |
| speed result | `{name}: speed test: 48.3 Mbit/s down, 9.12 Mbit/s up.` |
| speed test failed | `{name}: speed test not completed (the server could not be reached).` |
| `--check` | `{name}: test message. Notifications of this box arrive in this chat.` |

A value that was not measured is left out, never shown as 0: a failed test has no rate, a test with one
direction names that one. A time is left out (the length stays, it is measured on the monotonic clock) when
the clock was not set when the outage began, and for an outage that was already open when the bot started
(the record does not say whether the clock was set then). The cause of an outage and the reason of a failed
test are `nmbd`'s codes shown through a table of texts; a code the table does not know is shown as the code;
a text that has not a code's form (lower-case letters, digits, `_`, at most 32) is left out. No other text of
a status record can be part of a message. The texts exist in the 11 languages of `language`
(`internal/bot/msg/texts.json`); the ten translations were written by the implementer and were **not read by
a speaker of each language**.

## Log lines

One JSON object per line on stdout (procd sends them to the system log): `time`, `level`, `comp` (`bot`),
`event`, `values`, `pid`, `seq`. Values are codes and counts only; a value that is not a code is written as
`invalid`. No token, chat id, message text or text of Telegram is ever in a line. At most 30 lines in 60
seconds; an equal line within 60 seconds is counted (`repeats` on the next line), lines over the cap are
counted (`dropped`).

| Event | When | Values |
| :--- | :--- | :--- |
| `bot_start` | the loop starts | `chats`: how many ids are listed |
| `bot_secret_in_conf` | `nmb.conf` names `token` or `allowed_chat_ids` (never read) | |
| `bot_refused_no_secret` | switched on without a usable secret file | `reason` |
| `bot_start_failed` | the lock or the roots file failed | `reason`: `not_locked`, `roots_refused`, `no_texts`, `bad_deps` |
| `bot_state` | the state changed | `state`: `ok`, `waiting_status` (no fresh record of `nmbd`'s), `waiting_clock`, `waiting_line`, `offline`, `tls_untrusted`, `unauthorized`, `rate_limited` |
| `bot_sent` | Telegram took a message | `count`: since the start |
| `bot_dropped` | an event or a chat's copy was dropped | `reason`: `queue_full`, `too_old`, `chat_refused` (403 or 400 for that chat), `too_long`; `count`: of that reason since the start |
| `bot_panic` | a panic in the loop (its text is not written); exit 70 | |
| `bot_stop` | a stop signal | `sent`, `waiting` |

## What it changes

`--set-secret` and `--clear-secret` write and remove `/etc/nmb/bot-secret`. Nothing else is written by any
option: no state file, no status file, no lock, nothing on the USB stick (the bot's user cannot write there).
The daemon changes its own ids, limits and `oom_score_adj`, and sends messages.

## Example

```sh
$ nmb-bot --check
sent 1 of 1
$ logread -e nmb-bot | tail -n 2
{"time":"2026-11-30T12:00:15Z","level":"info","comp":"bot","event":"bot_start","values":{"chats":1},"pid":2114,"seq":1}
{"time":"2026-11-30T12:00:15Z","level":"info","comp":"bot","event":"bot_state","values":{"state":"ok"},"pid":2114,"seq":2}
```

## General build (PC, Raspberry Pi; package S-11g)

On x86-64 and ARM `nmb-bot` is the service `nmb-bot.service` (`packaging/systemd/nmb-bot.service`): its
own system user `nmb-bot` (`packaging/sysusers.d/nmb-bot.conf`) with `nmbd` as supplementary group, no
capability, no root, the system read-only, the same seccomp filter as `nmbd` (installed before the first
socket). It asks `nmbd` only, over `nmbd`'s control socket: `status.get`, `speed.results`, `probe.outages`,
`speed.run_engine` and `speed.job`. `nmbd`'s peer table gives the user `nmb-bot` the component `bot`, and in
the general build exactly these verbs name it as a caller (`internal/routerd/botverbs_general.go`);
`speed.run` (a root's run), `speed.stop` and every other verb stay closed. `speed.run_engine` (package
S-11h) runs one engine of the set, or `all`, and is admitted like a run from the web page (against every
cap). In the router build nothing of this changes.

**What it does:** alerts on outage start and end and on a finished speed test (`notify_speed`), the router
bot's engine unchanged, except that a result of a test started from a chat is told once, by the command
(the engine does not see it); a daily summary at `[telegram] summary_hour` of `/etc/nmb/nmb.conf` (0 to 23,
default 8, local time; read at the bot's start, shown read-only in the web settings list) while the clock is
synchronised; and answers in the listed private chats, with inline buttons as in Python (the menu under
`/help`, Refresh / Speed test / Status / Menu under `/ping`, the languages under `/lang`):

| Command (aliases) | Answer |
| :--- | :--- |
| `/status` | line up, down (since when) or unknown; the last outage; a running test; the newest result; the clock when it is not synchronised |
| `/results` (`/last`) | the newest finished row of each speed engine: down, up, ping, time; `--` for what was not measured |
| `/outages` | the open outage and the last five, newest first, with length and cause |
| `/ping` | each probe target's latest minute from `nmbd`'s status record: mean round trip and loss, "no answer" or "no samples" |
| `/test [engine]` (`/speedtest`, `/speed`) | asks `nmbd` for a run (`speed.run_engine`) of the named engine, `all`, or without a word the box's automated engine; says the job id and sends the job's rows when it is done; one at a time from the bot; an engine not on the box is refused with that reason |
| `/report [24h\|7d\|31d]` (`/dossier`) | asks `nmbd` for the SLA dossier of the window (`report.dossier`, then `report.part` in 32 KiB parts; size and SHA-256 checked) in this chat's language and sends it as an HTML file (`sendDocument`); default 24h; any other window is refused before `nmbd` is asked |
| `/wifi` (`/wlan`), `/adblock` (`/pihole`, `/sinkhole`), `/dyndns` (`/duckdns`), `/drivers` (`/driver`) | read-only state from `nmbd`'s summaries (`wifi.status`, `adblock.status`, `dyndns.status`, `drivers.status`; `internal/botstat`): Wi-Fi state, radios and the box's own connection with its frequency; the ad blocker's state and lists on; DynDNS on/off, provider, last result and time; missing firmware files and devices without a driver from the maintenance helper's report. Counts and state words only: no network name, address, key or domain. A service that does not answer is "did not answer"; nothing is changed (the web page does that). `/vpn` also answers as `/wireguard` and `/pivpn` and adds OpenVPN's state, port and device count (`vpn.status`) |
| `/tasks` (`/top`, `/ps`), `/kill [SERVICE]`, `/backup`, `/purge N` | the owner's service commands (`internal/bot/chat/services.go`; `nmbd`'s `services.status`, `service.restart`, `backup.list`, `backup.save`, `history.purge`, `internal/botstat`). `/tasks` lists the NMB services of the maintenance helper's fixed list with their state, memory (MiB) and CPU time (s) as systemd counts them ("--" when it does not); no other process is shown. `/kill` without a word shows the services as buttons; `/kill nmb-wg` (or `nmb-wg.service`) asks for a confirmation tap, and the tap has `nmbd` write the helper's restart request; a pid or any other unit is refused by the bot and again by `nmbd` and the helper. `/backup` lists the stored backups (slot, time, size) with a button that stores a new one (without secrets; the oldest is replaced when all slots are full). `/purge N` (N from 1 to 3650) asks for a tap, then deletes the measured rows older than N days: samples, minutes, speed tests, port checks and closed outages; events, alerts, own actions and the setup history stay; refused while the clock is not synchronised. A tap is good once, in its own chat, for its own command, within 2 minutes; a message of unknown age holds no action. Each action is a line in `nmbd`'s log (`bot_service_restart`, `bot_backup_stored`, `bot_history_purge`) and in the bot's (`bot_service_action`, codes only) |
| `/sla` | what the report's verdict means: the four verdicts in the dossier's words with the fixed thresholds (uptime 99 % / 99.8 %, loss 2.5 % / 0.5 %, 60 % of the tests at the required speed, a throttled or blocked port); asks nothing |
| `/ai`, `/diag`, `/llm`, `/heal`, `/audit`, `/repair`, `/mode` | Python's commands whose feature the native build has not got yet (the LLM bundle, self-repair; the network mode lives in nmb-netd and is set on the web page): the answer says the command is not in this version; nothing is asked or changed, an argument is ignored |
| `/lang [code]` (`/language`) | without a code the eleven languages as buttons; with one, this chat's language from now on (kept in `/var/lib/nmb-bot/languages`, the service's state folder; other chats keep the secret file's `language`) |
| `/help` (`/start`, `/menu`) | the list and the menu buttons, with a pointer to `/donate` |
| `/donate` (`/support`) | the project's four donation addresses (`internal/donate`) in the chat's language, each with a Telegram copy button (`copy_text`; a press copies, nothing comes back to the bot) |
| `/tailscale` (`/mesh`; general build only, TS-INSTALL) | Tailscale's state from the system tailscaled (read only), the box's Tailscale IPv4 and MagicDNS name, and while a login is needed the login link, so a box with no display can be added; the owner's private chat only, fresh messages only, one answer per 5 s; not in `/help`'s menu |

A button press is taken only from a listed person in that person's private chat (the check of a message)
and is answered (`answerCallbackQuery`); a press that arrives in the first answer after the bot's start or
after a failed poll is of unknown age, so it starts no test.

A private chat that is not listed is told its id, at most once in 10 minutes; groups and channels get
nothing. A message older than 120 s (by the `Date` header of Telegram's answer) is dropped; `/test` of
unknown age is not run. At most 6 commands at once per chat, one more every 10 s. The bot sends at most one
message per second to a chat and 25 per second in all, and waits Telegram's `retry_after`.

**The token** is in `/etc/nmb/bot-secret` (root:root 0600), written by `nmb-bot --set-secret` as root from
standard input (on a terminal with the echo off). A line replaces its key in the stored file and the other
keys are kept: `printf 'chat_ids = 4242\n' | nmb-bot --set-secret` changes the chats and keeps the token. systemd reads it as root (`LoadCredential=`) and hands the
service a copy only its user can read (`/run/credentials/nmb-bot.service/bot-secret`). The bot puts the token into the request path at send time only; it
is never logged, never an argument or variable, and never on the web page. Without the file the unit does
not start; with no chat id the bot writes one line and exits 0.

Install, as root, after `nmbd`:

1. `install -m 0755 nmb-bot /usr/bin/nmb-bot`
2. `install -m 0644 sysusers.d/nmb-bot.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `systemctl restart nmbd` (nmbd reads the bot's user at its start)
4. `install -d -m 0755 /etc/nmb` (if missing), then `nmb-bot --set-secret` and type
   `token = ...`, `chat_ids = ...` and the optional lines; Ctrl-D
5. `install -m 0644 systemd/nmb-bot.service /etc/systemd/system/ && systemctl daemon-reload`
6. `systemctl enable --now nmb-bot.service`

<!-- nmb-bot-help-full-begin -->
```text
Usage: nmb-bot --help | --version | --daemon | --set-secret | --clear-secret |
       --pair | --check | --check-token | --pair-code

nmb-bot is the Telegram bot of NetworkMeasureBox on a PC or a Raspberry Pi
(general build). It runs as nmb-bot.service under its own user, never as
root, and asks nmbd only, over nmbd's control socket; it listens on
nothing. It sends a message when the line went down and when it is back,
a daily summary (at the [telegram] summary_hour setting, default 8,
local time), with [telegram] daily_report = true the previous day's SLA
report as an HTML file at 00:05 local time, and answers the listed
private chats, with buttons: /status,
/ping, /results, /outages, /test [engine|all], /lang (each chat's own
language), /help.
--help and --version change nothing and need no root.

Options:
  -h, --help      print this text and exit
  --version       print the build information and exit
  --daemon        run as the bot (started by nmb-bot.service, not by hand;
                  refused as root). It reads the secret file that systemd
                  hands to the service (/run/credentials/nmb-bot.service/
                  bot-secret, a copy of /etc/nmb/bot-secret) and installs
                  its seccomp filter before it opens a socket. Without a
                  usable file (a token and at least one chat id) it writes
                  one log line and exits. It writes log lines to standard
                  output.
  --set-secret    as root: read lines from standard input and store them in
                  /etc/nmb/bot-secret (root:root, 0600). Never an argument.
                  On a terminal nothing is shown; end with Ctrl-D. A line
                  replaces its key in the stored file and the other keys
                  are kept, so the token is typed only the first time.
                  Lines:
                    token = <the bot's token>
                    chat_ids = <id>[,<id>...]   (1 to 4 private chats)
                    language = en|hu|de|fr|uk|es|it|pt|pt_br|ro|zh
                    name = <what messages call the box, 1 to 24 letters,
                            digits, spaces, "-" and "_">
                    notify_speed = all|failed|none
                  A private chat that is not listed and writes to the bot
                  is told its id. Then: systemctl restart nmb-bot
  --clear-secret  as root: remove /etc/nmb/bot-secret, then stop the bot:
                  systemctl stop nmb-bot
  --pair          as root, with the bot stopped: ask Telegram once for the
                  messages that wait (none is confirmed) and print each
                  person who wrote to the bot privately: "id <n>[ seen <s>
                  s ago][ (listed)]". Stores nothing. The web page's
                  Settings -> Telegram bot does the same and adds the id.
  --check         as root: send the test message to each listed chat and
                  print "sent <n> of <m>"; exit 1 unless every chat took it.
  --check-token   read "token = <token>" from standard input, ask Telegram
                  (getMe) once and print "token ok" or "token refused".
                  Stores nothing. The web page's root helper runs it
                  before it stores a new token.
  --pair-code     as root, with the bot stopped: read "code = <code>" from
                  standard input and print, like --pair, only the people
                  who sent exactly that code to the bot privately. Stores
                  nothing. The web page shows the owner the code.

Exit status: 0 for --help, --version, a bot stopped by SIGTERM or SIGINT, a
bot without a usable secret file (one log line says why), --set-secret and
--clear-secret when the file was written or removed, --pair when it
asked Telegram, --check when every chat took the message; 2 for any other use;
1 when the output cannot be written, a command was refused (its reason
code on stderr), or the bot could not install its filter; 70 after a
panic.
```
<!-- nmb-bot-help-full-end -->
