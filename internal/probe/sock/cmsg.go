package sock

import (
	"encoding/binary"
	"syscall"
)

// The receive timestamp in the control data of one datagram (brief M-01 6.5). The header of a
// control message is struct cmsghdr in host byte order: its length field is a size_t (4 bytes
// on a 32-bit kernel, 8 on a 64-bit one), then level and type (int). Messages are aligned to
// the size of a pointer. SCM_TIMESTAMPNS_NEW carries struct __kernel_timespec (two 64-bit
// fields on every architecture); SCM_TIMESTAMPNS_OLD carries the architecture's timespec (two
// 32-bit fields on mips, mipsle and arm; two 64-bit ones on amd64 and arm64), so the old form
// is decoded by the platform's length and refused with any other. Python decodes the old form as two 64-bit fields only
// (icmp.py@ad3758c:154-162), which on a 32-bit kernel gives no timestamp.
const (
	// SO_TIMESTAMPNS_NEW (== SCM_TIMESTAMPNS_NEW) is 64 in asm-generic/socket.h and in the mips
	// header (kernel 5.1 on); Go's frozen syscall package has no name for it, and
	// golang.org/x/sys/unix is not linked into the router build (decision D3 of
	// docs/briefs/M-01-notes.md). TestOptionNumbers pins both against x/sys/unix for every GOARCH.
	soTimestampnsNew  = 64
	soTimestampnsOld  = 35 // SO_TIMESTAMPNS_OLD (syscall.SO_TIMESTAMPNS); pinned by TestOptionNumbers
	scmTimestampnsNew = soTimestampnsNew
	scmTimestampnsOld = soTimestampnsOld
	timespec32Len     = 8
	timespec64Len     = 16
	nsPerSec          = 1_000_000_000
	// cmsgHdrRest is the size of cmsghdr's level and type fields.
	cmsgHdrRest = 8
)

// cmsgLenBytes is the size of cmsghdr's length field (a size_t), which is also the alignment of
// the messages.
func cmsgLenBytes() int { return syscall.SizeofCmsghdr - cmsgHdrRest }

// KernelStamp finds the receive timestamp in oob: ns since 1970, or false when there is none
// that is well formed (a wrong length, nsec outside 0..999,999,999, a negative second).
func KernelStamp(oob []byte) (int64, bool) {
	for len(oob) >= syscall.SizeofCmsghdr {
		l := cmsgLen(oob)
		if l < syscall.SizeofCmsghdr || l > uint64(len(oob)) {
			return 0, false
		}
		level := int32(binary.NativeEndian.Uint32(oob[cmsgLenBytes():])) // #nosec G115 -- the bit pattern of an int
		typ := int32(binary.NativeEndian.Uint32(oob[cmsgLenBytes()+4:])) // #nosec G115 -- the bit pattern of an int
		data := oob[syscall.SizeofCmsghdr:l]
		if level == syscall.SOL_SOCKET {
			if ns, ok := decode(typ, data); ok {
				return ns, true
			}
		}
		next := align(l)
		if next >= uint64(len(oob)) {
			break
		}
		oob = oob[next:]
	}
	return 0, false
}

func cmsgLen(b []byte) uint64 {
	if cmsgLenBytes() == 4 {
		return uint64(binary.NativeEndian.Uint32(b))
	}
	return binary.NativeEndian.Uint64(b)
}

func align(n uint64) uint64 {
	a := uint64(cmsgLenBytes()) // #nosec G115 -- 4 or 8
	return (n + a - 1) &^ (a - 1)
}

// decode reads a timespec of the message type: the new form is two 64-bit fields; the old one
// is the platform's struct timespec, two longs (a long has the width of cmsghdr's length field
// on Linux), and any other length is refused.
func decode(typ int32, data []byte) (int64, bool) {
	var sec, nsec int64
	switch {
	case typ == scmTimestampnsNew && len(data) == timespec64Len,
		typ == scmTimestampnsOld && len(data) == timespec64Len && cmsgLenBytes() == 8:
		sec = int64(binary.NativeEndian.Uint64(data))      // #nosec G115 -- the bit pattern of a time64_t
		nsec = int64(binary.NativeEndian.Uint64(data[8:])) // #nosec G115 -- the bit pattern of a long long
	case typ == scmTimestampnsOld && len(data) == timespec32Len && cmsgLenBytes() == 4:
		sec = int64(int32(binary.NativeEndian.Uint32(data)))      // #nosec G115 -- the bit pattern of a 32-bit time_t
		nsec = int64(int32(binary.NativeEndian.Uint32(data[4:]))) // #nosec G115 -- the bit pattern of a 32-bit long
	default:
		return 0, false
	}
	if sec < 0 || nsec < 0 || nsec >= nsPerSec || sec > (1<<63-1)/nsPerSec-1 {
		return 0, false
	}
	return sec*nsPerSec + nsec, true
}
