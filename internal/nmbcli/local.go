//go:build !router

package nmbcli

import (
	"fmt"
	"io"

	"nmb/internal/donate"
)

// Texts of donate, as Python's nmb-cli donate.
const (
	donateHead = "Support the project: NetworkMeasureBox is free and open source; a donation keeps the work going.\n" +
		"Send only the coin of the network shown, and check the address after pasting.\n\n"
	donateIndent = "  "
)

// local runs the commands served by the program itself.
func local(d Deps, c call) int {
	switch c.name {
	case "help":
		_, _ = io.WriteString(d.Stdout, usage())
		return ExitOK
	case "version":
		if c.json {
			return writeJSON(d, map[string]string{"version": d.Version})
		}
		_, _ = fmt.Fprintf(d.Stdout, "nmb-cli %s\n", d.Version)
		return ExitOK
	case "donate":
		return showDonate(d, c)
	}
	return menu(d, c)
}

// showDonate prints the addresses from internal/donate, the one list every screen reads.
func showDonate(d Deps, c call) int {
	if c.json {
		type addr struct {
			Key     string `json:"key"`
			Network string `json:"network"`
			Address string `json:"address"`
		}
		var out []addr
		for _, a := range donate.Addresses() {
			out = append(out, addr{a.Key, a.Network, a.Address})
		}
		return writeJSON(d, out)
	}
	_, _ = io.WriteString(d.Stdout, donateHead+donate.PlainText(donateIndent)+"\n")
	return ExitOK
}
