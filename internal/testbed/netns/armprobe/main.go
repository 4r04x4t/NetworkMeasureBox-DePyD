// Command armprobe is the helper of the netns test TestArmBinaryInHostMadeNamespace (brief F-06
// 5.4.4, decision Q4, the optional run N-arm). Built for arm64 or arm v7, it is started by the
// amd64 bed inside a node the bed made, under qemu-*-static through the kernel's binfmt handler.
// It prints its architecture, the links it sees by netlink, and whether it reaches the TCP server
// given with -dial (a reserved address): code light on netlink, inside a host-made namespace.
package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
)

// dialLimit bounds the connection attempt of the probe.
const dialLimit = 10 * time.Second

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("armprobe", flag.ContinueOnError)
	fs.SetOutput(errw)
	dial := fs.String("dial", "", "host:port of a TCP server with a reserved address")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	at, err := netip.ParseAddrPort(*dial)
	if err != nil || !reserved.IsReserved(at.Addr()) {
		fmt.Fprintf(errw, "armprobe: -dial %q is not a reserved host:port\n", *dial)
		return 2
	}
	names, err := links()
	if err != nil {
		fmt.Fprintf(errw, "armprobe: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "arch %s\nlinks %s\n", runtime.GOARCH, strings.Join(names, ","))
	if err := exchange(at); err != nil {
		fmt.Fprintf(out, "dial failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, "dial ok")
	return 0
}

func links() ([]string, error) {
	c, err := nl.Dial(unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	all, err := c.Links()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range all {
		names = append(names, l.Name)
	}
	sort.Strings(names)
	return names, nil
}

// exchange sends two bytes and reads two back (the test's server answers the first two bytes).
func exchange(at netip.AddrPort) error {
	d := net.Dialer{Timeout: dialLimit}
	c, err := d.Dial("tcp", at.String())
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("hi")); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 2))
	return err
}
