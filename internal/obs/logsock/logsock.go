//go:build !router

// Package logsock is a log-only control socket (package SMALLGAPS a): for a service that has no
// control socket of its own (nmb-bot), it answers the three log verbs of svclog (log.get,
// log.level, log.tail) to one peer uid only (nmbd, checked with SO_PEERCRED). It takes one
// request line, answers one line and closes. Nothing else is offered: no setting, no command.
package logsock

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
)

// Limits of the exchange.
const (
	RequestMax  = 512
	ResponseMax = 1 << 20
	readBound   = 3 * time.Second
	byMax       = 32
)

// Request is one log verb.
type Request struct {
	Verb       string `json:"verb"`
	Level      string `json:"level,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
	MaxMinutes int    `json:"max_minutes,omitempty"`
	By         string `json:"by,omitempty"`
	Q          string `json:"q,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}

// Reply is the answer: the State (Log), the Page (Tail), Purged items, or a refusal code.
type Reply struct {
	OK     bool            `json:"ok"`
	Code   string          `json:"code,omitempty"`
	Log    json.RawMessage `json:"log,omitempty"`
	Tail   json.RawMessage `json:"tail,omitempty"`
	Purged json.RawMessage `json:"purged,omitempty"`
}

var errRequest = errors.New("logsock: request refused")

// ParseRequest reads one request strictly: known members only, a log verb, bounded numbers and
// texts, nothing after the object.
func ParseRequest(b []byte) (Request, error) {
	if len(b) == 0 || len(b) > RequestMax {
		return Request{}, errRequest
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Request
	if err := dec.Decode(&r); err != nil || dec.More() {
		return Request{}, errRequest
	}
	if (!svclog.IsVerb(r.Verb) && r.Verb != svclog.VerbPurge) || r.Minutes < 0 || r.Minutes > svclog.TTLMinMax || r.MaxMinutes < 0 ||
		r.MaxMinutes > svclog.TTLMinMax || r.Limit < 0 || r.Limit > svclog.TailMax || len(r.Q) > svclog.QMax ||
		len(r.Level) > 8 || len(r.By) > byMax {
		return Request{}, errRequest
	}
	return r, nil
}

// Answer runs one parsed request on the service's log.
func Answer(lg *svclog.Svc, r Request) Reply {
	switch r.Verb {
	case svclog.VerbTail:
		pg, code := lg.Tail(r.Level, r.Q, r.Limit, nil)
		if code != "" {
			return Reply{Code: code}
		}
		b, _ := json.Marshal(pg)
		return Reply{OK: true, Tail: b}
	case svclog.VerbPurge:
		cl, code := lg.Purge(obslog.ScopeAll)
		if code != "" {
			return Reply{Code: code}
		}
		b, _ := json.Marshal(cl)
		return Reply{OK: true, Purged: b}
	}
	st, code := lg.Answer(r.Verb, r.Level, r.Minutes, r.MaxMinutes, r.By)
	if code != "" {
		return Reply{Code: code}
	}
	b, _ := json.Marshal(st)
	return Reply{OK: true, Log: b}
}

// Server answers on a listener.
type Server struct {
	Listener *net.UnixListener
	PeerUID  uint32
	Log      *svclog.Svc
	Now      func() time.Time
}

// Listen makes the socket at path (a stale one of an earlier start removed) with mode 0666:
// the peer's uid is the gate. Call it before the process's own seccomp filter (no chmod after).
func Listen(path string) (*net.UnixListener, error) {
	_ = os.Remove(path)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve accepts until ctx ends or the listener fails; one connection at a time.
func (s *Server) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { _ = s.Listener.Close() })
	defer stop()
	for {
		c, err := s.Listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.handle(c)
	}
}

func (s *Server) handle(c *net.UnixConn) {
	defer func() { _ = c.Close() }()
	if uid, ok := PeerUID(c); !ok || uid != s.PeerUID {
		return // no answer to a stranger
	}
	_ = c.SetDeadline(s.Now().Add(readBound))
	line, err := bufio.NewReaderSize(c, RequestMax+1).ReadSlice('\n')
	rep := Reply{Code: "invalid"}
	if err == nil {
		if r, perr := ParseRequest(line); perr == nil {
			rep = Answer(s.Log, r)
		}
	}
	b, _ := json.Marshal(rep)
	_, _ = c.Write(append(b, '\n'))
}

// PeerUID is the connected peer's uid (SO_PEERCRED).
func PeerUID(c *net.UnixConn) (uint32, bool) {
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

// Call sends one request to the socket at path and reads the answer (nmbd's side).
func Call(ctx context.Context, path string, r Request, deadline time.Time) (Reply, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return Reply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(deadline)
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Reply{}, err
	}
	line, err := bufio.NewReaderSize(io.LimitReader(c, ResponseMax+1), 64<<10).ReadBytes('\n')
	if err != nil || len(line) > ResponseMax {
		return Reply{}, errors.New("logsock: no answer")
	}
	var rep Reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return Reply{}, err
	}
	return rep, nil
}
