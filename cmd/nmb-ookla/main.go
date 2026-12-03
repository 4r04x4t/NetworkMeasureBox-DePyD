//go:build !router

// Command nmb-ookla is nmb-ookla.service (package M-10): the one program that starts Ookla's
// pinned Speedtest CLI, for nmbd only, over /run/nmb-ookla/ookla.sock. nmbd itself has no
// fork or exec (its seccomp filter); see internal/ooklasvc.
package main

import (
	"fmt"
	"io"
	"os"

	"nmb/internal/ooklasvc"
)

const usage = `Usage: nmb-ookla --serve | --help

  --serve   run the service (started by nmb-ookla.service as user nmb-ookla).
            It answers nmbd's requests to run Ookla's pinned program once.
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return ooklasvc.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	}
	_, _ = fmt.Fprint(stderr, usage)
	return 2
}
