//go:build !router

package main

import (
	"errors"
	"io"

	"nmb/internal/donate"
)

// donateEntry is --donate of the full build (package SUPPORT), alone; the router build has no
// --donate, so its image stays as it was. It changes nothing and needs no root.
func donateEntry(args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 || args[0] != "--donate" {
		return 0, false
	}
	if len(args) > 1 {
		return usageError(stderr, errors.New("--donate takes no other option")), true
	}
	return write(stdout, stderr, donateText()), true
}

// donateText is --donate's output: Python's "nmb-cli donate", the addresses from internal/donate.
func donateText() string {
	return "Support the project: NetworkMeasureBox is free and open source; a donation keeps the work going.\n" +
		"Send only the coin of the network shown, and check the address after pasting.\n\n" + donate.PlainText("  ") + "\n"
}
