//go:build !router

package nmbcli

import "strings"

// usageHead and usageTail frame the command table's help lines; docs/cli/nmb-cli.md holds
// the whole text (TestHelpMatchesReference).
const (
	usageHead = "Usage: nmb-cli [--web] [--json] <command> [argument] [options]\n\nCommands:\n"
	usageTail = `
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
`
)

// usage is the --help text.
func usage() string {
	var b strings.Builder
	b.WriteString(usageHead)
	for _, c := range commands() {
		b.WriteString("  " + c.help + "\n")
	}
	b.WriteString(usageTail)
	return b.String()
}
