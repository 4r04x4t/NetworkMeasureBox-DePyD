//go:build !router

// Command nmb-proxy is nmb-proxy.service (brief N-11p): the optional HTTP CONNECT proxy on the
// owner's networks, and a small status command for root. See internal/proxy.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"nmb/internal/proxy"
)

const usage = `Usage: nmb-proxy --serve | status | --help

  --serve   run the proxy (started by nmb-proxy.service as user nmb-proxy). It listens only on
            the box's owner networks, takes CONNECT to allowed ports with the owner's
            credentials, and never connects to the box itself or a private address.
  status    the state and counters, as JSON (never a target)
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return proxy.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 1 && args[0] == "status":
		rep, err := proxy.CallCtl(context.Background(), proxy.SocketPath, proxy.CtlRequest{Verb: "status"}, time.Now().Add(5*time.Second))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "nmb-proxy: the proxy does not answer: %v\n", err)
			return 1
		}
		b, _ := json.MarshalIndent(rep, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}
	_, _ = fmt.Fprint(stderr, usage)
	return 2
}
