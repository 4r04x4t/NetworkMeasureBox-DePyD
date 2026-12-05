//go:build !router

package wifi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"nmb/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The control socket protocol of wpa_supplicant (wpa_supplicant/ctrl_iface_unix.c): one datagram
// per command on a SOCK_DGRAM Unix socket; the client binds a socket of its own, and the answer
// comes back to it. Unsolicited events start with "<" and are only sent to an attached client;
// this client never attaches, and drops such a datagram if one comes.

const (
	replyMax  = 16 << 10 // a SCAN_RESULTS answer is not read (the kernel's list is); STATUS is small
	ctrlBound = 5 * time.Second
)

// ErrCtrl is a command wpa_supplicant answered with FAIL (or another unexpected answer).
var ErrCtrl = errors.New("wpa_supplicant: command failed")

var ctrlSeq atomic.Uint64

// Ctrl is one client of a wpa_supplicant control socket.
type Ctrl struct {
	mu    sync.Mutex
	c     *net.UnixConn
	local string
	clk   clock.Clock // the socket deadline's time
}

// Dial connects to the control socket at path; the client's own socket is made in dir (both in
// netd's runtime folder, mode 0700).
func Dial(path, dir string, clk clock.Clock) (*Ctrl, error) {
	local := filepath.Join(dir, fmt.Sprintf("c-%d-%d", os.Getpid(), ctrlSeq.Add(1)))
	_ = os.Remove(local)
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	return &Ctrl{c: c, local: local, clk: clk}, nil
}

// Close closes the socket and removes the client's own name.
func (c *Ctrl) Close() error {
	err := c.c.Close()
	_ = os.Remove(c.local)
	return err
}

// Request sends one command and returns its answer. The command may hold the passphrase: it is
// never part of an error.
func (c *Ctrl) Request(ctx context.Context, cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	dl := c.clk.Wall().Add(ctrlBound)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = c.c.SetDeadline(dl)
	if _, err := c.c.Write([]byte(cmd)); err != nil {
		return "", fmt.Errorf("wpa_supplicant: send %s: %w", verbOf(cmd), err)
	}
	buf := make([]byte, replyMax)
	for {
		n, err := c.c.Read(buf)
		if err != nil {
			return "", fmt.Errorf("wpa_supplicant: answer to %s: %w", verbOf(cmd), err)
		}
		if n > 0 && buf[0] == '<' {
			continue // an event, not our answer
		}
		return string(buf[:n]), nil
	}
}

// ok sends a command whose answer must be OK.
func (c *Ctrl) ok(ctx context.Context, cmd string) error {
	a, err := c.Request(ctx, cmd)
	if err != nil {
		return err
	}
	if strings.TrimSpace(a) != "OK" {
		return fmt.Errorf("%w: %s", ErrCtrl, verbOf(cmd))
	}
	return nil
}

// verbOf is the command's first word and, for SET_NETWORK, its variable; never a value.
func verbOf(cmd string) string {
	f := strings.Fields(cmd)
	switch {
	case len(f) == 0:
		return "-"
	case f[0] == "SET_NETWORK" && len(f) >= 3:
		return f[0] + " " + f[2]
	}
	return f[0]
}

// quote is wpa_supplicant's quoted string form; the caller has checked that s has no control
// character (the parser takes everything between the first and the last quote).
func quote(s string) string { return `"` + s + `"` }

// hexSSID is the SSID in the hex form of the config parser, so any byte is safe.
func hexSSID(s string) string { return fmt.Sprintf("%x", s) }
