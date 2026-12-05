//go:build !router

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"

	"nmb/internal/speed"
	"nmb/internal/speedstore"
)

// The general build's row columns and the HTTP engines' link-bound dial (package M-04c, brief
// M-04c section 11 S1, REQ-CL-0175, REQ-CL-0199).

// clientIPEngine is client_ip_source for an address the engine's server reported.
const clientIPEngine = "engine"

// errLinkMismatch is a dial of the other family than the admitted link's.
var errLinkMismatch = errors.New("runner: link_mismatch")

// boundDialer binds an HTTP engine's connections to the admitted link's family: a literal of the
// other family is refused, a name is looked up for that family only, and the dial is the
// runner's own (S1). The bytes are then counted on the link they used.
type boundDialer struct {
	r        *Runner
	family   int
	mismatch atomic.Bool
}

func (r *Runner) boundDial(family int) *boundDialer { return &boundDialer{r: r, family: family} }

func (b *boundDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errors.New("runner: only tcp")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	ip, err := b.addr(ctx, host)
	if err != nil {
		return nil, err
	}
	tcp := "tcp4"
	if b.family == 6 {
		tcp = "tcp6"
	}
	return b.r.runDial()(ctx, tcp, netip.AddrPortFrom(ip, uint16(p)).String()) // #nosec G115 -- 16 bits parsed
}

// addr is the host's address of the bound family.
func (b *boundDialer) addr(ctx context.Context, host string) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Zone() != "" || ip.Is4() != (b.family == 4) {
			b.mismatch.Store(true)
			return netip.Addr{}, errLinkMismatch
		}
		return ip, nil
	}
	look := b.r.o.Lookup
	if look == nil {
		return netip.Addr{}, errors.New("runner: no resolver")
	}
	network := "ip4"
	if b.family == 6 {
		network = "ip6"
	}
	ctx, cancel := b.r.o.Clock.WithTimeout(ctx, resolveBound)
	defer cancel()
	addrs, err := look(ctx, network, host)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, a := range addrs {
		if a = a.Unmap(); a.IsValid() && a.Is4() == (b.family == 4) {
			return a, nil
		}
	}
	b.mismatch.Store(true)
	return netip.Addr{}, errLinkMismatch
}

// withMark adds "name": true to an engine record (an object; anything else is left as it is).
func withMark(raw []byte, name string) []byte {
	m := map[string]json.RawMessage{}
	if len(raw) > 0 && (json.Unmarshal(raw, &m) != nil || m == nil) {
		return raw
	}
	m[name] = json.RawMessage("true")
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// httpRecord is what the runner maps of an HTTP engine's record (M-17 record: the columns
// speed.Result has no member for).
type httpRecord struct {
	PingUs   *int64 `json:"ping_us"`
	JitterUs *int64 `json:"jitter_us"`
	ClientIP string `json:"client_ip"`
	serverRecord
}

// rowExtras maps an HTTP engine's record to its row: ping and jitter when measured, and the
// client address only when it is a public one (REQ-CL-0175, REQ-CL-0199; else NULL).
func (r *Runner) rowExtras(row *speedstore.Row, res speed.Result, j *job) {
	r.boundColumns(row)
	if r.codeOf(j) == engineCode {
		iperfColumns(row, iperfList())
		return
	}
	var rec httpRecord
	if len(res.RawJSON) == 0 || json.Unmarshal(res.RawJSON, &rec) != nil {
		return
	}
	serverColumns(row, rec.serverRecord)
	if !r.multi() {
		return
	}
	if rec.PingUs != nil && *rec.PingUs >= 0 {
		row.PingUs = rec.PingUs
	}
	if rec.JitterUs != nil && *rec.JitterUs >= 0 {
		row.JitterUs = rec.JitterUs
	}
	if a, err := netip.ParseAddr(rec.ClientIP); err == nil && public(a.Unmap()) {
		if a.Unmap().Is4() {
			row.ClientIP = ptr(a.Unmap().String())
		} else {
			row.ClientIPv6 = ptr(a.String())
		}
		row.ClientIPSource = ptr(clientIPEngine)
	}
}

// cgnat is the shared address space (RFC 6598).
func cgnat() netip.Prefix { return netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10) }

// public: a global unicast address that is not private, shared (CGNAT) or link-local.
func public(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat().Contains(a)
}
