//go:build !router

// Command nmb-iperf3 is nmb-iperf3.service (package G3c): the box's own iPerf3 server for the
// owner's networks, and a small command line for root over its control socket. See
// internal/iperfsrv.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/iperfsrv/svc"
)

const usage = `Usage: nmb-iperf3 --serve | status | on | off | --help

  --serve   run the service (started by nmb-iperf3.service as user nmb-iperf3). While on, it
            serves iPerf3 tests (TCP, one at a time, at most 120 s and 16 streams) on port 5201
            to devices of the box's own private networks; nmb-netd opens the port on the
            owner's side only. Off until switched on.
  status    the state and the counts, as JSON
  on, off   switch the server on or off (kept across restarts)
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	var r ctlproto.Request
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return svc.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 1 && args[0] == "status":
		r = ctlproto.Request{Verb: ctlproto.VerbStatus}
	case len(args) == 1 && (args[0] == ctlproto.StateOn || args[0] == ctlproto.StateOff):
		r = ctlproto.Request{Verb: ctlproto.VerbSet, State: args[0]}
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	rep, err := ctlproto.Call(context.Background(), svc.SocketPath, r, time.Now().Add(10*time.Second))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-iperf3: the service does not answer: %v\n", err)
		return 1
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = fmt.Fprintln(stdout, string(b))
	if !rep.OK {
		return 1
	}
	return 0
}
