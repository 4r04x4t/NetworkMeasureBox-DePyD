//go:build router

package main

// usage is the --help text. docs/cli/nmbd.md carries the same text; a test keeps them equal.
const usage = `Usage: nmbd --help | --version | --daemon | --status [--json] | --results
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
`
