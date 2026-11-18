package statefile

import (
	"errors"
	"reflect"
	"syscall"

	"nmb/internal/statefile/strictjson"
)

// readChunk is the size of one read call of a strict read.
const readChunk = 32 << 10

// Read reads name strictly (F-04c 3.9.1 "Reading"; brief 3.11.4): openat with
// O_NOFOLLOW|O_NONBLOCK (a link is refused, a FIFO does not block), then fstat: a regular file,
// one link, the expected owner, at most max_bytes; the read itself stops at max_bytes + 1. Any
// refusal is an *Error whose reason is one of AbsentReasons: the file is absent, never a default.
func (d *Dir) Read(name string, r FileRule) ([]byte, error) {
	var out []byte
	err := d.use("read", name, func(dirfd int) error {
		if err := r.checkRead(); err != nil {
			return &Error{Op: "read", File: d.file(name), Reason: ReasonBadRule, Err: err}
		}
		fd, err := d.ops.Openat(dirfd, name, readFlags, 0)
		if err != nil {
			return &Error{Op: "read", File: d.file(name), Reason: openReason(err), Err: err}
		}
		defer func() { _ = d.ops.Close(fd) }()
		if reason, err := d.checkOpenFile(fd, r); reason != "" {
			return &Error{Op: "read", File: d.file(name), Reason: reason, Err: err}
		}
		data, reason, err := readLimited(d.ops, fd, r.MaxBytes)
		if reason != "" {
			return &Error{Op: "read", File: d.file(name), Reason: reason, Err: err}
		}
		out = data
		return nil
	})
	return out, err
}

// checkOpenFile is the fstat check of an opened file: regular, one link, owner, size.
func (d *Dir) checkOpenFile(fd int, r FileRule) (Reason, error) {
	var st syscall.Stat_t
	if err := d.ops.Fstat(fd, &st); err != nil {
		return ReasonIO, err
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG, uint64(st.Nlink) != 1:
		return ReasonNotRegular, nil
	case st.Uid != r.UID:
		return ReasonWrongOwner, nil
	case st.Size > r.MaxBytes:
		return ReasonOversized, nil
	}
	return "", nil
}

// readLimited reads to the end, refusing more than limit bytes.
func readLimited(ops Ops, fd int, limit int64) ([]byte, Reason, error) {
	var out []byte
	buf := make([]byte, min(int64(readChunk), limit+1))
	for {
		n, err := ops.Read(fd, buf)
		if err != nil {
			return nil, ReasonIO, err
		}
		if n == 0 {
			return out, "", nil
		}
		if int64(len(out)+n) > limit {
			return nil, ReasonOversized, nil
		}
		out = append(out, buf[:n]...)
	}
}

// ReadJSON reads name strictly and decodes it into v, a non-nil pointer: one strict JSON value
// (UTF-8, no duplicate member names, integers within ±(2^53 − 1)), members matched by their exact
// names and unknown members ignored (F-04c 3.9.1; strictjson.Decode: a member "UNTIL" is unknown
// and left out, never the value of until). v is changed only when the whole decode succeeded; a
// file that does not parse or does not fit v's shape is ReasonBadJSON.
func (d *Dir) ReadJSON(name string, r FileRule, v any) error {
	target := reflect.ValueOf(v)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return &Error{Op: "read", File: d.file(name), Reason: ReasonBadRule, Err: errors.New("v must be a non-nil pointer")}
	}
	data, err := d.Read(name, r)
	if err != nil {
		return err
	}
	fresh := reflect.New(target.Elem().Type())
	if err := strictjson.Decode(data, fresh.Interface(), strictjson.IgnoreUnknown); err != nil {
		return &Error{Op: "read", File: d.file(name), Reason: ReasonBadJSON, Err: err}
	}
	target.Elem().Set(fresh.Elem())
	return nil
}
