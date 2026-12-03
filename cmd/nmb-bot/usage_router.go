//go:build router

package main

// usage is the --help text. docs/cli/nmb-bot.md carries the same text; a test keeps them equal.
const usage = `Usage: nmb-bot --help | --version | --daemon | --set-secret | --clear-secret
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
`
