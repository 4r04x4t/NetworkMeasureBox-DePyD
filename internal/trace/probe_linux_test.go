//go:build linux

package trace

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"syscall"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

func loopbackProber(t *testing.T, method string, dst netip.Addr) *sockProber {
	t.Helper()
	// a real clock: the socket's read deadline is real time
	p, err := openSock(clock.New(nil, nil), method, dst)
	if errors.Is(err, syscall.EACCES) {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonKnobUnset, "net.ipv4.ping_group_range does not cover the test's group")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// A UDP probe to a closed loopback port comes back as port unreachable from the destination
// through the error queue, with no privilege.
func TestLoopbackUDPReachesTheDestination(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	p := loopbackProber(t, MethodUDP, lo)
	r, err := p.Probe(context.Background(), 1, 7)
	if err != nil || r.Kind != KindReached || r.From != lo {
		t.Fatalf("reply %+v err %v", r, err)
	}
}

func TestLoopbackICMPReachesTheDestination(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	p := loopbackProber(t, MethodICMP, lo)
	r, err := p.Probe(context.Background(), 1, 3)
	if err != nil || r.Kind != KindReached || r.From != lo {
		t.Fatalf("reply %+v err %v", r, err)
	}
}

func TestProbeStopsWithTheContext(t *testing.T) {
	// UDP to a documentation address: nothing answers within the wait on a test machine (or
	// the send fails at once); a cancelled context ends the wait at once either way.
	p := loopbackProber(t, MethodUDP, reserved.IPv4(reserved.BlockInternet, 1))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := p.clk.Mono()
	_, _ = p.Probe(ctx, 1, 1)
	if p.clk.Mono().Sub(start) > ProbeWait/2 {
		t.Fatal("a cancelled probe waited")
	}
}

func extErrBytes(origin, typ, code byte, sa []byte) []byte {
	b := make([]byte, eeLen, eeLen+len(sa))
	b[eeOriginOff], b[eeTypeOff], b[eeCodeOff] = origin, typ, code
	return append(b, sa...)
}

func TestParseExtErr(t *testing.T) {
	sa4 := make([]byte, 16)
	binary.NativeEndian.PutUint16(sa4, syscall.AF_INET)
	hop := router.As4()
	copy(sa4[sa4AddrOff:], hop[:])
	e, ok := parseExtErr(extErrBytes(originICMP, icmp4TimeExc, 0, sa4))
	if !ok || e.offender != router || kindOf(false, e.typ, e.code) != KindTimeExceeded {
		t.Fatalf("v4: %+v %v", e, ok)
	}
	sa6 := make([]byte, 28)
	binary.NativeEndian.PutUint16(sa6, syscall.AF_INET6)
	v6 := netip.MustParseAddr("2001:db8::1").As16()
	copy(sa6[sa6AddrOff:], v6[:])
	e, ok = parseExtErr(extErrBytes(originICMP6, icmp6Unreach, icmp6PortUnr, sa6))
	if !ok || e.offender.String() != "2001:db8::1" || kindOf(true, e.typ, e.code) != KindReached {
		t.Fatalf("v6: %+v %v", e, ok)
	}
	if _, ok := parseExtErr(extErrBytes(1, 0, 0, nil)); ok {
		t.Fatal("a local error counted")
	}
}

func TestProbeSeq(t *testing.T) {
	if probeSeq(true, false, nil, basePort+5) != 5 || probeSeq(true, false, nil, 53) != -1 {
		t.Fatal("udp port")
	}
	q := []byte{icmp4Echo, 0, 0, 0, 0, 0, 0x01, 0x02}
	if probeSeq(false, false, q, 0) != 0x102 || probeSeq(false, true, q, 0) != -1 {
		t.Fatal("echo sequence")
	}
}

func FuzzParseExtErr(f *testing.F) {
	f.Add(extErrBytes(originICMP, icmp4TimeExc, 0, make([]byte, 16)))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		e, ok := parseExtErr(b)
		if ok && len(b) < eeLen {
			t.Fatal("short message accepted")
		}
		_ = kindOf(len(b)%2 == 0, e.typ, e.code)
		_ = probeSeq(false, false, b, 0)
	})
}
