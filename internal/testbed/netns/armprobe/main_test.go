package main

import (
	"bytes"
	"net/netip"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

// The probe refuses an address that is not reserved, and bad arguments, before any netlink or
// network use.
func TestProbeRefusesBadArguments(t *testing.T) {
	unspecified := netip.AddrPortFrom(netip.IPv4Unspecified(), 7).String() // not a reserved address
	good := netip.AddrPortFrom(reserved.IPv4(reserved.BlockBoxWAN, 2), 7).String()
	for _, args := range [][]string{{}, {"-dial", "x"}, {"-dial", unspecified}, {"-dial", good, "extra"}} {
		var out, errw bytes.Buffer
		if code := run(args, &out, &errw); code != 2 || out.Len() != 0 {
			t.Errorf("%q: exit %d, output %q", args, code, out.String())
		}
	}
}
