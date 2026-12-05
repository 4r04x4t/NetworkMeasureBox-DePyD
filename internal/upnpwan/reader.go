package upnpwan

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Reader limits.
const (
	discoverEvery = 10 * time.Minute // a found or missing gateway service is asked again after it (Python's cache)
	discoverWait  = 2 * time.Second
	readWait      = 5 * time.Second
	maxRouteBytes = 64 << 10
	rtfGateway    = 0x2
)

// Gateway is the IPv4 default gateway of a /proc/net/route table; false: none.
func Gateway(table []byte) (netip.Addr, bool) {
	if len(table) > maxRouteBytes {
		return netip.Addr{}, false
	}
	sc := bufio.NewScanner(bytes.NewReader(table))
	for first := true; sc.Scan(); first = false {
		f := strings.Fields(sc.Text())
		if first || len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		raw, herr := hex.DecodeString(f[2])
		if err != nil || herr != nil || len(raw) != 4 || flags&rtfGateway == 0 {
			continue
		}
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], binary.BigEndian.Uint32(raw))
		if a := netip.AddrFrom4(b); !a.IsUnspecified() {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// Reader reads the WAN counters, finding the gateway's service at most every discoverEvery.
type Reader struct {
	Clock clock.Clock
	Route func() ([]byte, error) // the /proc/net/route table
	mu    sync.Mutex
	at    clock.Mono
	asked bool
	ctl   *url.URL
}

// Bytes is the gateway's WAN rx+tx; false when no gateway answers.
func (r *Reader) Bytes(ctx context.Context) (uint64, bool) {
	ctl := r.control(ctx)
	if ctl == nil {
		return 0, false
	}
	cctx, cancel := r.Clock.WithTimeout(ctx, readWait)
	defer cancel()
	rx, tx, err := Counters(cctx, ctl)
	if err != nil {
		return 0, false
	}
	return rx + tx, true
}

func (r *Reader) control(ctx context.Context) *url.URL {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.Clock.Mono()
	if r.asked && now.Sub(r.at) < discoverEvery {
		return r.ctl
	}
	r.asked, r.at, r.ctl = true, now, nil
	table, err := r.Route()
	if err != nil {
		return nil
	}
	gw, ok := Gateway(table)
	if !ok {
		return nil
	}
	cctx, cancel := r.Clock.WithTimeout(ctx, discoverWait)
	defer cancel()
	if u, err := Discover(cctx, gw); err == nil {
		r.ctl = u
	}
	return r.ctl
}
