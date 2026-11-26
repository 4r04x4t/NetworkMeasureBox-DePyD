// Command qemufwd is the PC's end of the malta guest's one network forward (package DIAG-1, for
// system:speedtest of M-04a): QEMU's guestfwd runs it once per guest connection with the guest's
// side on stdin and stdout, and it relays that to one TCP address on the PC at a capped rate in
// each direction. With nc in its place the PC's iperf3 server pushed some 14 MB in 3 s into the
// forward's queue, which the guest drains at 4-5 Mbit/s, so every download overran the engine's
// deadline. Reading the server's side only as fast as the cap lets the bytes through keeps that
// queue short: the server's socket fills and TCP holds the server back.
//
//	qemufwd -connect HOST:PORT [-down-bps N] [-up-bps N]
//
// -down-bps caps the bytes from the address to the guest, -up-bps the other way (bits per
// second, at least minBPS). Exit status: 0 when both sides ended, 1 on a failed connect or relay,
// 2 on a usage error. A test tool of the PC; never part of a package.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
	// defaultBPS: 1 Mbit/s per connection. The guest's speed test opens a control connection
	// and two streams; two capped streams stay below the 4-5 Mbit/s the guest drains.
	defaultBPS = 1_000_000
	minBPS     = 8_000
	// chunk is the most one read takes: at the cap's rate its wait stays short.
	chunk = 4096
	// readBuffer is the socket receive buffer asked for on the PC's side, so that little more
	// than the cap's share waits there.
	readBuffer = 16 << 10
	dialWait   = 5 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, in io.Reader, out io.Writer, stderr io.Writer) int {
	fs := flag.NewFlagSet("qemufwd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("connect", "", "HOST:PORT on the PC")
	down := fs.Int64("down-bps", defaultBPS, "cap towards the guest, bit/s")
	up := fs.Int64("up-bps", defaultBPS, "cap from the guest, bit/s")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *addr == "" || *down < minBPS || *up < minBPS {
		_, _ = fmt.Fprintln(stderr, "usage: qemufwd -connect HOST:PORT [-down-bps N] [-up-bps N] (N >= 8000)")
		return exitUsage
	}
	conn, err := net.DialTimeout("tcp", *addr, dialWait)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "qemufwd: connect:", err)
		return exitFail
	}
	defer func() { _ = conn.Close() }()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(readBuffer)
	}
	if err := relay(conn, in, out, realClock{}, *down, *up); err != nil {
		_, _ = fmt.Fprintln(stderr, "qemufwd:", err)
		return exitFail
	}
	return exitOK
}

// halfCloser is a connection whose write side can be closed alone.
type halfCloser interface {
	CloseWrite() error
}

// relay copies conn to out and in to conn, each capped, until both directions ended. The guest's
// end of input closes conn's write side; the address's end ends the relay.
func relay(conn io.ReadWriteCloser, in io.Reader, out io.Writer, c clock, down, up int64) error {
	upDone := make(chan error, 1)
	go func() {
		err := capped(conn, in, newBucket(c, up))
		if hc, ok := conn.(halfCloser); ok {
			_ = hc.CloseWrite()
		}
		upDone <- err
	}()
	errDown := capped(out, conn, newBucket(c, down))
	// the address closed: what the guest still sends has nowhere to go
	_ = conn.Close()
	errUp := <-upDone
	if errors.Is(errUp, net.ErrClosed) {
		errUp = nil
	}
	return errors.Join(errDown, errUp)
}

// capped copies src to dst in chunks, each taken only when the bucket allows it.
func capped(dst io.Writer, src io.Reader, b *bucket) error {
	buf := make([]byte, chunk)
	for {
		b.wait(chunk)
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			b.took(n)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
