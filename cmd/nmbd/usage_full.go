//go:build !router

package main

// usage is the --help text of the full build (PC, Raspberry Pi, ARM boxes; package P-10a).
// docs/cli/nmbd.md carries the same text; a test keeps them equal.
const usage = `Usage: nmbd --help | --version | --daemon | --status [--json] | --results
            | --outages | --speedtest | --speedtest-cancel | --web-password
            | --web-password-clear

nmbd is the native NetworkMeasureBox program. --help and --version change
nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --daemon     run as the measuring daemon (started by nmbd.service as user
               nmbd, not by hand). It pings its targets every 500 ms and
               writes minute summaries, and records an outage when every
               target is lost for 15 seconds. It writes log lines to
               standard output, its run markers, minute file and control
               socket below /run/nmbd, and minute files, outages and speed
               test rows below /var/lib/nmbd. Its read-only web page (TCP
               port 8080) is off until a password is set with
               --web-password and [web] enabled = true is in nmb.conf. It
               refuses to start without its seccomp filter, and this build
               has no filter for its architecture yet: until it has one,
               --daemon and the five commands that ask the daemon or set
               its password print one line on stderr and exit with 1. It
               takes no other option.
  --status     ask the running daemon for its status record and print it,
               one "key: value" line each (as root or as user nmbd). It
               writes nothing else and takes no other option but --json.
  --json       with --status: print the answer as one JSON object
  --results    as root: ask the running daemon for its speed test rows and
               print each as one JSON line, oldest first. It takes no other
               option.
  --outages    as root: ask the running daemon for the outages of the line
               it recorded and print each as one JSON line, oldest first,
               the open one last. It takes no other option.
  --speedtest  run one speed test now, in the foreground and without the
               daemon, with the speed engines of this build (LibreSpeed),
               and print one JSON line per engine. It takes no other
               option.
  --speedtest-cancel
               not available in this build: a usage error.
  --web-password
               as root: read the password of the web page from standard
               input (one line, 10 to 128 bytes; never an argument, never
               a terminal: pipe it, for example
               read -rs P && printf '%s\n' "$P" | nmbd --web-password),
               store it as a slow hash in /etc/nmb/web-login (root, the
               group of user nmbd, 0640) and print "web-login: set". Every
               open session of the page ends. It takes no other option.
  --web-password-clear
               as root: remove /etc/nmb/web-login; the page's sessions end
               and its port stays closed from the next start. It takes no
               other option.

Exit status: 0 for --help, --version, a daemon stopped by SIGTERM,
SIGINT or SIGQUIT, --status when the daemon answered with a fresh record
in the state ok, --results and --outages when every row was printed
(also none), --speedtest when its run ended well, and --web-password and
--web-password-clear when the file was written or removed; 2 for any
other use; 1 when the output cannot be written, the build information is
missing, the daemon cannot start (no seccomp filter, run folder refused,
another instance running), --status found no daemon, a record that is
not fresh, or a state other than ok, --results or --outages could not
ask the daemon or got a bad answer, --speedtest failed, or
--web-password was refused (its reason code on stderr); 70 after a
panic.
`
