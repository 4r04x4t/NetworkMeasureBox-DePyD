//go:build !router

// Command nmb-netd is nmb-netd.service (brief N-01 5.7): the general build's network daemon,
// the only process with CAP_NET_ADMIN. nmbd reads its status over /run/nmb-netd/netd.sock; see
// internal/netdsvc.
package main

import (
	"fmt"
	"io"
	"os"

	"nmb/internal/netdsvc"
)

const usage = `Usage: nmb-netd --serve | --help

  --serve   run the network daemon (started by nmb-netd.service as user nmb-netd with
            CAP_NET_ADMIN). It tunes the network sysctls, removes NMB's own dead default
            routes and keeps the measuring link; nmbd --status shows its state.
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return netdsvc.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	}
	_, _ = fmt.Fprint(stderr, usage)
	return 2
}
