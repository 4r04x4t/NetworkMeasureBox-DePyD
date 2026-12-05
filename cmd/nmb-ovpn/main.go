//go:build !router

// Command nmb-ovpn is nmb-ovpn.service (brief N-14): the controller of the OpenVPN server, and a
// small command line for root over its control socket. See internal/ovpn/svc.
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

	"nmb/internal/ovpn/svc"
	"nmb/internal/wg/ctlproto"
)

const usage = `Usage: nmb-ovpn --serve | status | start | stop | add NAME [ENDPOINT] | delete NAME | import DIR | --help

  --serve          run the controller (started by nmb-ovpn.service as user nmb-ovpn); it runs
                   the openvpn program as its child while the server is on
  status           the server's state and its clients, as JSON
  start, stop      switch the server on or off (the setting follows)
  add NAME [EP]    add a client and print its profile once (its key is never kept);
                   EP is the address the device dials, host or host:port
  delete NAME      revoke a client: its certificate goes on the CRL and its session ends
  import DIR       (root, service stopped) take the Python box's CA, server certificate and
                   tls-crypt key from DIR (for example /var/lib/nmb/openvpn); its clients keep
                   working, their keys are not read
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--serve":
		return svc.ServeSystem(stderr)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 2 && args[0] == "import":
		return doImport(args[1], stdout, stderr)
	}
	r, ok := request(args)
	if !ok {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	rep, err := ctlproto.Call(context.Background(), svc.SocketPath, r, clock.New(nil, nil).Wall().Add(30*time.Second))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-ovpn: the service does not answer: %v\n", err)
		return 1
	}
	return print(stdout, rep)
}

func doImport(dir string, stdout, stderr io.Writer) int {
	res, err := svc.Import(dir, svc.Store{Dir: svc.StateDir})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-ovpn: import refused: %v\n", err)
		return 1
	}
	b, _ := json.Marshal(res)
	_, _ = fmt.Fprintln(stdout, string(b))
	return 0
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
		r := ctlproto.Request{Verb: "client.add", Name: args[1]}
		if len(args) == 3 {
			r.Endpoint = args[2]
		}
		return r, true
	case len(args) == 2 && args[0] == "delete":
		return ctlproto.Request{Verb: "client.delete", Name: args[1]}, true
	}
	return ctlproto.Request{}, false
}
