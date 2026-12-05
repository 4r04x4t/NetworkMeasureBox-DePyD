//go:build !router

// Command nmb-wg is nmb-wg.service (brief N-13): the WireGuard server of the box, and a small
// command line for root over its control socket. See internal/wg/svc.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"nmb/internal/clock"
	"os"
	"time"

	"nmb/internal/wg/ctlproto"
	"nmb/internal/wg/svc"
)

const usage = `Usage: nmb-wg --serve | status | start | stop | add NAME [ENDPOINT] | delete NAME | --help

  --serve          run the server (started by nmb-wg.service as user nmb-wg). It keeps the
                   kernel WireGuard link nmbwg0 and its peers.
  status           the server's state and its peers, as JSON
  start, stop      switch the server on or off (the setting follows)
  add NAME [EP]    add a peer and print its client profile once (it is never shown again);
                   EP is the address the device dials, host or host:port
  delete NAME      revoke a peer: its tunnel stops at once
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--serve" {
		return svc.ServeSystem(stderr)
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	}
	r, ok := request(args)
	if !ok {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	rep, err := ctlproto.Call(context.Background(), svc.SocketPath, r, clock.New(nil, nil).Wall().Add(15*time.Second))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-wg: the service does not answer: %v\n", err)
		return 1
	}
	return print(stdout, rep)
}

func print(stdout io.Writer, rep ctlproto.Reply) int {
	if len(rep.Issued) > 0 {
		var is svc.Issued
		if json.Unmarshal(rep.Issued, &is) == nil {
			_, _ = fmt.Fprint(stdout, is.Profile)
			return 0
		}
	}
	var buf bytes.Buffer
	b, _ := json.Marshal(rep)
	_ = json.Indent(&buf, b, "", "  ")
	_, _ = fmt.Fprintln(stdout, buf.String())
	if !rep.OK {
		return 1
	}
	return 0
}

func request(args []string) (ctlproto.Request, bool) {
	switch {
	case len(args) == 1 && (args[0] == "status" || args[0] == "start" || args[0] == "stop"):
		return ctlproto.Request{Verb: args[0]}, true
	case (len(args) == 2 || len(args) == 3) && args[0] == "add":
		r := ctlproto.Request{Verb: "peer.add", Name: args[1]}
		if len(args) == 3 {
			r.Endpoint = args[2]
		}
		return r, true
	case len(args) == 2 && args[0] == "delete":
		return ctlproto.Request{Verb: "peer.delete", Name: args[1]}, true
	}
	return ctlproto.Request{}, false
}
