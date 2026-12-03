package nl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"

	"nmb/platform"
)

// Error codes of the platform error (F-04d 4.0.5) that this layer gives.
const (
	CodeUnsupported = "unsupported"
	CodeNotFound    = "not_found"
	CodeExists      = "exists"
	CodeRefused     = "refused"
	CodePermission  = "permission"
	CodeBusy        = "busy"
	CodeTimeout     = "timeout"
	CodeLost        = "lost"
	CodeInternal    = "internal"
)

// maxReason caps the kernel's extended-acknowledgement text kept in an error (brief N-01 5.2).
const maxReason = 256

// maxErrno is the largest errno a kernel returns (MAX_ERRNO, include/linux/err.h).
const maxErrno = 4095

// ErrResync says that events were lost (ENOBUFS, a truncated or oversized datagram): the
// subscriber must read a full snapshot by a dump (F04d-R08).
var ErrResync = errors.New("nl: events were lost: read a full snapshot")

// codeOf maps a kernel errno to the platform error code.
func codeOf(e syscall.Errno) string {
	switch e {
	case unix.EPERM, unix.EACCES:
		return CodePermission
	case unix.ENOENT, unix.ENODEV, unix.ESRCH, unix.ENXIO:
		return CodeNotFound
	case unix.EEXIST:
		return CodeExists
	case unix.EBUSY:
		return CodeBusy
	case unix.EOPNOTSUPP, unix.EAFNOSUPPORT, unix.EPROTONOSUPPORT, unix.ENOPROTOOPT:
		return CodeUnsupported
	case unix.EAGAIN, unix.ETIMEDOUT:
		return CodeTimeout
	}
	return CodeRefused
}

// errnoError is the platform error of a refused system or kernel call. needs names the
func errnoError(op, object string, e syscall.Errno, reason string) *platform.Error {
	return &platform.Error{Op: op, Object: object, Code: codeOf(e), Errno: errnoName(e), Reason: clip(reason)}
}

// errnoName is the symbolic name of an errno ("EEXIST"), or its number.
func errnoName(e syscall.Errno) string {
	if n := unix.ErrnoName(e); n != "" {
		return n
	}
	return strconv.Itoa(int(e))
}

// sysError turns the error of a socket call into a platform error.
func sysError(op, object string, err error) error {
	var e syscall.Errno
	if errors.As(err, &e) {
		return errnoError(op, object, e, "")
	}
	return &platform.Error{Op: op, Object: object, Code: CodeInternal, Reason: clip(err.Error())}
}

// clip keeps at most maxReason bytes of a text from the kernel; it is kept, never interpreted.
func clip(s string) string {
	if len(s) > maxReason {
		return s[:maxReason]
	}
	return s
}

// Extended acknowledgement attributes (linux/netlink.h, enum nlmsgerr_attrs).
const (
	extAckMsg     = 1             // NLMSGERR_ATTR_MSG
	nlmsgerrFixed = 4 + HeaderLen // int error + struct nlmsghdr
	errCodeLen    = 4             // the int error
)

// parseAck reads struct nlmsgerr. It returns nil for an acknowledgement (error 0), the errno and
// the kernel's text for a refusal, and ErrMalformed for bytes that are no nlmsgerr. flags are
// those of the error message itself (NLM_F_CAPPED, NLM_F_ACK_TLVS).
func parseAck(order binary.ByteOrder, flags uint16, b []byte) (syscall.Errno, string, error) {
	if len(b) < errCodeLen {
		return 0, "", fmt.Errorf("%w: error message of %d bytes", ErrMalformed, len(b))
	}
	code := int32(order.Uint32(b)) // #nosec G115 -- the kernel writes a signed int here
	if code == 0 {
		return 0, "", nil
	}
	if code > 0 || code < -maxErrno {
		return 0, "", fmt.Errorf("%w: error code %d", ErrMalformed, code)
	}
	e := syscall.Errno(uint32(-code)) // #nosec G115 -- 1..maxErrno, checked above
	text := ""
	if flags&flagAckTLVs != 0 {
		text = extAckText(order, flags, b)
	}
	return e, text, nil
}

// extAckText reads the kernel's message from an extended acknowledgement: the attributes follow
// the echoed request, which is only its header when the kernel capped it. A text that cannot be
// read is left out; it never turns an errno into success.
func extAckText(order binary.ByteOrder, flags uint16, b []byte) string {
	if len(b) < nlmsgerrFixed {
		return ""
	}
	start := nlmsgerrFixed
	if flags&flagCapped == 0 {
		echoed := int64(order.Uint32(b[errCodeLen:]))
		if echoed < HeaderLen || echoed > int64(len(b)-errCodeLen) {
			return ""
		}
		start = errCodeLen + align(int(echoed)) // #nosec G115 -- at most len(b), checked above
	}
	if start > len(b) {
		return ""
	}
	attrs, err := ParseAttrs(order, b[start:])
	if err != nil {
		return ""
	}
	if a, ok := Find(attrs, extAckMsg); ok {
		return clip(a.String())
	}
	return ""
}

// parseDone reads the int a NLMSG_DONE carries: 0, or the negative errno of a dump that failed
// part way (netlink_dump_done, net/netlink/af_netlink.c). An old kernel sends no int. Its
// extended-acknowledgement attributes (if any) follow the int directly and are not read.
func parseDone(order binary.ByteOrder, b []byte) (syscall.Errno, error) {
	if len(b) < errCodeLen {
		return 0, nil
	}
	e, _, err := parseAck(order, 0, b[:errCodeLen])
	return e, err
}
