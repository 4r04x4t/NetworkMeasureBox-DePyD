//go:build !router

// Command nmb-adblock is nmb-adblock.service (brief N-12): the DNS blocker and LAN forwarder of
// router mode, and a small command line for root over its control socket. See internal/adblock.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"nmb/internal/clock"
	"os"
	"strconv"
	"time"

	"nmb/internal/adblock/ctlproto"
	"nmb/internal/adblock/lists"
	"nmb/internal/adblock/svc"
)

const usage = `Usage: nmb-adblock --serve | status | on | off | pause SECONDS | update | lists |
                   list-enable ID | list-disable ID | --help

  --serve          run the blocker (started by nmb-adblock.service as user nmb-adblock). It
                   answers DNS on port 53 of the LAN address in router mode only, forwards to
                   the line's own resolvers and blocks the names of the lists you enabled.
  status           the state, today's counts and the lists, as JSON
  on, off          switch blocking on or off (forwarding goes on either way)
  pause SECONDS    blocking off for 1..86400 seconds
  update           download the enabled lists now
  lists            the lists you can enable, with their licence and terms
  list-enable ID   enable a list (read its terms first: "lists"); list-disable ID removes it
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
	if len(args) == 1 && args[0] == "lists" {
		b, _ := json.MarshalIndent(lists.Presets, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}
	r, ok := request(args)
	if !ok {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	rep, err := ctlproto.Call(context.Background(), svc.SocketPath, r, clock.New(nil, nil).Wall().Add(5*time.Second))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-adblock: the blocker does not answer: %v\n", err)
		return 1
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = fmt.Fprintln(stdout, string(b))
	if !rep.OK {
		return 1
	}
	return 0
}

func request(args []string) (svc.Request, bool) {
	on, off := true, false
	switch {
	case len(args) == 1 && args[0] == "status":
		return svc.Request{Verb: "status"}, true
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		return svc.Request{Verb: "set_state", State: args[0]}, true
	case len(args) == 1 && args[0] == "update":
		return svc.Request{Verb: "update"}, true
	case len(args) == 2 && args[0] == "pause":
		n, err := strconv.Atoi(args[1])
		return svc.Request{Verb: "pause", Seconds: n}, err == nil
	case len(args) == 2 && args[0] == "list-enable":
		return svc.Request{Verb: "lists.set", Preset: args[1], Enabled: &on}, true
	case len(args) == 2 && args[0] == "list-disable":
		return svc.Request{Verb: "lists.set", Preset: args[1], Enabled: &off}, true
	}
	return svc.Request{}, false
}
