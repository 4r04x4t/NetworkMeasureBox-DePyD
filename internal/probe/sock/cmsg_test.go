package sock

import (
	"encoding/binary"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Decision D3: the option numbers of the socket are this package's own constants; they are the
// values of golang.org/x/sys/unix for this GOARCH (go vet and the tests run on five).
func TestOptionNumbers(t *testing.T) {
	if soTimestampnsNew != unix.SO_TIMESTAMPNS_NEW || soTimestampnsOld != unix.SO_TIMESTAMPNS_OLD ||
		syscall.SO_RCVBUF != unix.SO_RCVBUF || syscall.SOL_SOCKET != unix.SOL_SOCKET {
		t.Fatalf("new %d/%d old %d/%d", soTimestampnsNew, unix.SO_TIMESTAMPNS_NEW, soTimestampnsOld, unix.SO_TIMESTAMPNS_OLD)
	}
}

// cmsg builds one control message of this platform's layout.
func cmsg(level, typ int32, data []byte) []byte {
	l := syscall.SizeofCmsghdr + len(data)
	b := make([]byte, align(uint64(l)))
	if cmsgLenBytes() == 4 {
		binary.NativeEndian.PutUint32(b, uint32(l)) // #nosec G115 -- a control message of at most a few dozen bytes
	} else {
		binary.NativeEndian.PutUint64(b, uint64(l))
	}
	binary.NativeEndian.PutUint32(b[cmsgLenBytes():], uint32(level)) // #nosec G115 -- the bit pattern of an int
	binary.NativeEndian.PutUint32(b[cmsgLenBytes()+4:], uint32(typ)) // #nosec G115 -- the bit pattern of an int
	copy(b[syscall.SizeofCmsghdr:], data)
	return b
}

func ts64(sec, nsec int64) []byte {
	b := make([]byte, 16)
	binary.NativeEndian.PutUint64(b, uint64(sec))      // #nosec G115 -- the bit pattern of a test time
	binary.NativeEndian.PutUint64(b[8:], uint64(nsec)) // #nosec G115 -- the bit pattern of a test time
	return b
}

func ts32(sec, nsec int32) []byte {
	b := make([]byte, 8)
	binary.NativeEndian.PutUint32(b, uint32(sec))      // #nosec G115 -- the bit pattern of a test time
	binary.NativeEndian.PutUint32(b[4:], uint32(nsec)) // #nosec G115 -- the bit pattern of a test time
	return b
}

// T-M01-31 (decode part), brief 6.5: the new form is two 64-bit fields on every architecture;
// the old one is the platform's timespec (8 bytes on a 32-bit platform such as mips, 16 on
// amd64 and arm64) and refused in the other length; a bad nsec, a negative second, another level or type, a cut header give none;
// the timestamp is found behind another control message.
func TestKernelStamp(t *testing.T) {
	const want = 1762862400*1_000_000_000 + 123456789
	sol := int32(syscall.SOL_SOCKET)
	other := cmsg(int32(syscall.IPPROTO_IP), 8, []byte{1, 2, 3, 4})
	cases := []struct {
		name string
		oob  []byte
		ok   bool
	}{
		{"new", cmsg(sol, scmTimestampnsNew, ts64(1762862400, 123456789)), true},
		{"old-32", cmsg(sol, scmTimestampnsOld, ts32(1762862400, 123456789)), cmsgLenBytes() == 4},
		{"old-64", cmsg(sol, scmTimestampnsOld, ts64(1762862400, 123456789)), cmsgLenBytes() == 8},
		{"behind-another", append(other, cmsg(sol, scmTimestampnsNew, ts64(1762862400, 123456789))...), true},
		{"nsec-too-big", cmsg(sol, scmTimestampnsNew, ts64(1, 1_000_000_000)), false},
		{"nsec-negative", cmsg(sol, scmTimestampnsOld, ts32(1, -1)), false},
		{"sec-negative", cmsg(sol, scmTimestampnsNew, ts64(-1, 0)), false},
		{"new-short", cmsg(sol, scmTimestampnsNew, ts32(1, 0)), false},
		{"wrong-level", cmsg(int32(syscall.IPPROTO_IP), scmTimestampnsNew, ts64(1, 0)), false},
		{"wrong-type", cmsg(sol, 99, ts64(1, 0)), false},
		{"empty", nil, false},
		{"cut-header", cmsg(sol, scmTimestampnsNew, ts64(1, 0))[:syscall.SizeofCmsghdr-1], false},
		{"length-past-end", cmsg(sol, scmTimestampnsNew, ts64(1, 0))[:syscall.SizeofCmsghdr+8], false},
	}
	for _, c := range cases {
		ns, ok := KernelStamp(c.oob)
		if ok != c.ok || (ok && ns != want) {
			t.Errorf("%s: %d %v, want ok %v", c.name, ns, ok, c.ok)
		}
	}
}

// FuzzTimespecCmsg (brief 8.2): any control data never panics, and a timestamp found is a time
// since 1970 with a valid nsec.
func FuzzTimespecCmsg(f *testing.F) {
	f.Add(cmsg(int32(syscall.SOL_SOCKET), scmTimestampnsNew, ts64(5, 6)))
	f.Add(cmsg(int32(syscall.SOL_SOCKET), scmTimestampnsOld, ts32(5, 6)))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, oob []byte) {
		if len(oob) > 64 {
			oob = oob[:64]
		}
		if ns, ok := KernelStamp(oob); ok && ns < 0 {
			t.Fatalf("negative %d", ns)
		}
	})
}
