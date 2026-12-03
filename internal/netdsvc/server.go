//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// The socket and its limits.
const (
	SocketPath  = "/run/nmb-netd/netd.sock"
	requestMax  = 64
	responseMax = 64 << 10
	ioBound     = 2 * time.Second
	opStatus    = "status"
)

// Server answers "status" to the allowed peer uids (SO_PEERCRED); nothing else is accepted.
type Server struct {
	Listener *net.UnixListener
	PeerUIDs []uint32
	Status   func() Status
	Clock    clock.Clock
	Logf     func(code string)
}

// Serve accepts until ctx ends or the listener fails; one connection at a time is enough for a
// status read and keeps a stranger from piling up goroutines.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = s.Listener.Close()
	}()
	for {
		c, err := s.Listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		s.handle(c)
	}
}

func (s *Server) handle(c *net.UnixConn) {
	defer func() { _ = c.Close() }()
	if uid, ok := peerUID(c); !ok || !slices.Contains(s.PeerUIDs, uid) {
		if s.Logf != nil {
			s.Logf("netd_peer_refused")
		}
		return
	}
	_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	line, err := bufio.NewReaderSize(c, requestMax+1).ReadSlice('\n')
	if err != nil || string(bytes.TrimSpace(line)) != opStatus {
		_, _ = c.Write([]byte(`{"refused":"bad_request"}` + "\n"))
		return
	}
	b, _ := json.Marshal(s.Status()) // plain types
	_, _ = c.Write(append(b, '\n'))
}

// peerUID is the connected peer's uid.
func peerUID(c *net.UnixConn) (uint32, bool) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || cerr != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}

// Dial opens netd's socket.
type Dial func(ctx context.Context) (net.Conn, error)

// ErrRefused is netd's refusal.
var ErrRefused = errors.New("netd: refused")

// Read asks netd for its status; the answer is bounded and read before the deadline.
func Read(ctx context.Context, dial Dial, clk clock.Clock) (Status, error) {
	c, err := dial(ctx)
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(ioBound))
	if _, err := c.Write([]byte(opStatus + "\n")); err != nil {
		return Status{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return Status{}, err
	}
	var st struct {
		Status
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &st); err != nil {
		return Status{}, err
	}
	if st.Refused != "" {
		return Status{}, ErrRefused
	}
	return st.Status, nil
}
