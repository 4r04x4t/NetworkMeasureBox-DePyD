//go:build !router

package main

// usage is the --help text of the full build (PC, Raspberry Pi, ARM boxes; package P-10a).
// docs/cli/nmbd.md carries the same text; a test keeps them equal.
const usage = `Usage: nmbd --help | --version | --daemon | --status [--json] | --results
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
  --wifi guest-on|guest-off|guest-scan|guest-connect|guest-disconnect|guest-status|guest-probe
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
`
