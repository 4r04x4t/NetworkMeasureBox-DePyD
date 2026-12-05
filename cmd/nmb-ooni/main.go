//go:build !router

// Command nmb-ooni is nmb-ooni.service (package M-13): the one program that holds and starts
// OONI's pinned miniooni, for nmbd only, over /run/nmb-ooni/ooni.sock. See internal/oonisvc.
package main

import (
	"fmt"
	"io"
	"os"

	"nmb/internal/oonisvc"
)

const usage = `Usage: nmb-ooni --serve | --help

  --serve   run the service (started by nmb-ooni.service as user nmb-ooni).
            It fetches OONI's pinned program only after the owner's consent on the
            web page (nmbd asks) and answers nmbd only.
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return oonisvc.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	}
	_, _ = fmt.Fprint(stderr, usage)
	return 2
}
