//go:build !router

package main

// usage is the --help text of the general build (PC, Raspberry Pi). docs/cli/nmb-bot.md
// carries the same text in its "-full" block; a test keeps them equal.
const usage = `Usage: nmb-bot --help | --version | --daemon | --set-secret | --clear-secret |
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
`
