//go:build !router

// Package upstream sends the blocker's questions on (brief N-12 4.5): plain DNS over UDP with TCP
// on TC=1, one connected socket and a fresh random ID per query, an answer taken only when it
// matches (RFC 5452 3), upstreams tried in health order within one budget.
package upstream

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// Attempt times (brief N-12 4.5.3).
const (
	UDPTime = time.Second
	TCPTime = 2 * time.Second
	maxRead = dns.MaxMsgSize
)

var errNoAnswer = errors.New("upstream: no matching answer")

// Question is what goes upstream: the client's question with RD, CD and AD; EDNS with DO.
type Question struct {
	Name        string
	Type, Class uint16
	RD, CD, AD  bool
	DO          bool
}

// msg builds the upstream message with a fresh random ID (never the client's).
func (q Question) msg() (*dns.Msg, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	m := &dns.Msg{MsgHdr: dns.MsgHdr{Id: binary.BigEndian.Uint16(b[:]), RecursionDesired: q.RD, CheckingDisabled: q.CD, AuthenticatedData: q.AD}}
	m.Question = []dns.Question{{Name: q.Name, Qtype: q.Type, Qclass: q.Class}}
	m.SetEdns0(1232, q.DO)
	return m, nil
}

// Matches is RFC 5452 3's check of an answer to m (the source is the connected socket's).
func Matches(a, m *dns.Msg) bool {
	return a.Response && a.Opcode == dns.OpcodeQuery && a.Id == m.Id && len(a.Question) == 1 &&
		strings.EqualFold(a.Question[0].Name, m.Question[0].Name) && a.Question[0].Qtype == m.Question[0].Qtype &&
		a.Question[0].Qclass == m.Question[0].Qclass
}

// Exchange asks one upstream: UDP first, TCP when the UDP answer is truncated.
func Exchange(ctx context.Context, to netip.AddrPort, q Question, deadline func(time.Duration) time.Time) (*dns.Msg, error) {
	m, err := q.msg()
	if err != nil {
		return nil, err
	}
	a, err := overUDP(ctx, to, m, deadline(UDPTime))
	if err != nil || !a.Truncated {
		return a, err
	}
	return overTCP(ctx, to, m, deadline(TCPTime))
}

func overUDP(ctx context.Context, to netip.AddrPort, m *dns.Msg, end time.Time) (*dns.Msg, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "udp", to.String())
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	_ = c.SetDeadline(end)
	w, err := m.Pack()
	if err != nil {
		return nil, err
	}
	if _, err := c.Write(w); err != nil {
		return nil, err
	}
	buf := make([]byte, maxRead)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, errNoAnswer
		}
		a := new(dns.Msg)
		if a.Unpack(buf[:n]) == nil && Matches(a, m) {
			return a, nil
		} // anything else is ignored; reading goes on until the deadline
	}
}

func overTCP(ctx context.Context, to netip.AddrPort, m *dns.Msg, end time.Time) (*dns.Msg, error) {
	d := net.Dialer{Deadline: end}
	c, err := d.DialContext(ctx, "tcp", to.String())
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(end)
	dc := &dns.Conn{Conn: c}
	if err := dc.WriteMsg(m); err != nil {
		return nil, err
	}
	a, err := dc.ReadMsg()
	if err != nil || !Matches(a, m) {
		return nil, errNoAnswer // a mismatched message on a stream: the connection is not trusted
	}
	return a, nil
}
