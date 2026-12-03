package sockdiag

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func msg(fam uint8, local, remote netip.AddrPort) []byte {
	b := make([]byte, msgLen)
	b[0] = fam
	binary.BigEndian.PutUint16(b[4:], local.Port())
	binary.BigEndian.PutUint16(b[6:], remote.Port())
	l, r := local.Addr().As16(), remote.Addr().As16()
	if fam == unix.AF_INET {
		l4, r4 := local.Addr().As4(), remote.Addr().As4()
		copy(b[8:], l4[:])
		copy(b[24:], r4[:])
	} else {
		copy(b[8:], l[:])
		copy(b[24:], r[:])
	}
	return b
}

func TestDecode(t *testing.T) {
	l, r := netip.MustParseAddrPort("192.0.2.1:22"), netip.MustParseAddrPort("192.0.2.2:40000")
	c, err := Decode(msg(unix.AF_INET, l, r))
	if err != nil || c.Local != l || c.Remote != r {
		t.Fatalf("%+v %v", c, err)
	}
	l6 := netip.MustParseAddrPort("[2001:db8::1]:8080")
	if c, err := Decode(msg(unix.AF_INET6, l6, r)); err != nil || c.Local != l6 {
		t.Fatalf("v6 %+v %v", c, err)
	}
	if _, err := Decode(make([]byte, 10)); err == nil {
		t.Error("short message decoded")
	}
	if _, err := Decode(make([]byte, msgLen)); err == nil {
		t.Error("unknown family decoded")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(make([]byte, msgLen))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = Decode(b) })
}
