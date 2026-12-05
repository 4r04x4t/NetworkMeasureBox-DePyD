//go:build !router

package nmbcli

// usage is the --help text; docs/cli/nmb-cli.md holds the same block (TestHelpMatchesReference).
const usage = `Usage: nmb-cli [--web] [--json] <command> [argument]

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
`
