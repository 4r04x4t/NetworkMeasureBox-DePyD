//go:build !router

package store

import (
	"context"
	"errors"
	"io"
	"net"
	"nmb/internal/clock"
	"time"

	"nmb/internal/addons/check"
	"nmb/internal/addons/format"
)

// Checker hands a file's bytes to the checker process and reads its verdict back with
// format.ReadVerdict. Any failure (no checker, a kill, a timeout, a verdict that does not hold)
// is ErrCheckFailed: the file is refused (fail closed).
type Checker interface {
	Check(ctx context.Context, kind format.Kind, file []byte) (format.Result, error)
}

// ErrCheckFailed is check_failed (P-09 5.2).
var ErrCheckFailed = errors.New("addon: check_failed")

// Timeout is the checker's wall time (P-09 5.2: 5 s).
const Timeout = 5 * time.Second

// SocketChecker dials the socket of nmb-addon-check.socket: systemd starts one sandboxed
// `nmbd --addon-check` per connection. nmbd itself has no fork or exec under its filter.
type SocketChecker struct {
	Path  string
	Clock clock.Clock // the checker's wall-time bound
}

// Check sends the request head and the file and reads at most format.VerdictMax+1 bytes.
func (s SocketChecker) Check(ctx context.Context, kind format.Kind, file []byte) (format.Result, error) {
	if len(file) > format.PackageLimit+1 {
		return format.Result{}, ErrCheckFailed
	}
	ctx, cancel := s.Clock.WithTimeout(ctx, Timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", s.Path)
	if err != nil {
		return format.Result{}, ErrCheckFailed
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	req := append(check.Request(kind, len(file)), file...)
	if _, err := conn.Write(req); err != nil {
		return format.Result{}, ErrCheckFailed
	}
	out, err := io.ReadAll(io.LimitReader(conn, format.VerdictMax+1))
	if err != nil {
		return format.Result{}, ErrCheckFailed
	}
	r, err := format.ReadVerdict(kind, out)
	if err != nil {
		return format.Result{}, ErrCheckFailed
	}
	return r, nil
}
