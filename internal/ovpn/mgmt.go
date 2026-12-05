//go:build !router

package ovpn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"nmb/internal/clock"
	"strconv"
	"strings"
	"time"
)

// Management socket bounds (brief N-14 4.3).
const (
	MgmtAnswerMax = 64 << 10
	MgmtTimeout   = 2 * time.Second
	maxClients    = 1024
)

// Management errors.
var (
	ErrMgmt       = errors.New("ovpn: management answer refused")
	ErrMgmtTooBig = errors.New("ovpn: management answer too large")
)

// Session is one connected client as OpenVPN reports it (status 3). A value OpenVPN did not give
// is absent (zero Addr/AddrPort, Since 0), never made up.
type Session struct {
	Name     string         `json:"name"`
	Real     netip.AddrPort `json:"real,omitzero"`
	Virtual4 netip.Addr     `json:"virtual4,omitzero"`
	Virtual6 netip.Addr     `json:"virtual6,omitzero"`
	RxBytes  uint64         `json:"rx_bytes"`
	TxBytes  uint64         `json:"tx_bytes"`
	Since    int64          `json:"since,omitempty"` // unix seconds
}

// ParseStatus3 reads the answer to `status 3` up to END. Notification lines (">...") are
// skipped; a CLIENT_LIST line that does not parse refuses the whole answer.
func ParseStatus3(b []byte) ([]Session, error) {
	if len(b) > MgmtAnswerMax {
		return nil, ErrMgmtTooBig
	}
	var out []Session
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimRight(ln, "\r")
		if ln == "END" {
			return out, nil
		}
		f := strings.Split(ln, "\t")
		if f[0] != "CLIENT_LIST" {
			continue
		}
		s, ok := parseClient(f)
		if !ok || len(out) >= maxClients {
			return nil, ErrMgmt
		}
		out = append(out, s)
	}
	return nil, ErrMgmt // no END
}

// parseClient reads CLIENT_LIST, CN, real, virtual, virtual6, rx, tx, since text, since time_t, ...
func parseClient(f []string) (Session, bool) {
	if len(f) < 9 || CheckName(f[1]) != nil {
		return Session{}, false
	}
	s := Session{Name: f[1]}
	var err error
	if s.RxBytes, err = strconv.ParseUint(f[5], 10, 64); err != nil {
		return Session{}, false
	}
	if s.TxBytes, err = strconv.ParseUint(f[6], 10, 64); err != nil {
		return Session{}, false
	}
	if t, err := strconv.ParseInt(f[8], 10, 64); err == nil && t > 0 {
		s.Since = t
	}
	s.Real, _ = parseReal(f[2])
	if a, err := netip.ParseAddr(f[3]); err == nil && a.Is4() {
		s.Virtual4 = a
	}
	if a, err := netip.ParseAddr(f[4]); err == nil && a.Is6() {
		s.Virtual6 = a
	}
	return s, true
}

// parseReal reads OpenVPN's real address: "udp4:1.2.3.4:5", "1.2.3.4:5" or "2001:db8::1:5" style.
func parseReal(s string) (netip.AddrPort, bool) {
	if i := strings.IndexByte(s, ':'); i > 0 && (strings.HasPrefix(s, "udp") || strings.HasPrefix(s, "tcp")) {
		s = s[i+1:] // "udp4:" or "tcp6-server:" before the address
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap, true
	}
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return netip.AddrPort{}, false
	}
	a, err1 := netip.ParseAddr(s[:i])
	p, err2 := strconv.ParseUint(s[i+1:], 10, 16)
	if err1 != nil || err2 != nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(a.Unmap(), uint16(p)), true
}

// ParseKill reads the answer to `kill <cn>`: true when a session was ended, false when none.
func ParseKill(line string) (bool, error) {
	line = strings.TrimRight(line, "\r\n")
	switch {
	case strings.HasPrefix(line, "SUCCESS:"):
		return true, nil
	case strings.HasPrefix(line, "ERROR:") && strings.Contains(line, "not found"):
		return false, nil
	}
	return false, ErrMgmt
}

// Mgmt talks to OpenVPN's management socket (unix, only this user may connect).
type Mgmt struct {
	Path  string
	Clock clock.Clock // the dial and socket deadline
}

func (m Mgmt) dial(ctx context.Context) (net.Conn, *bufio.Reader, error) {
	ctx, cancel := m.Clock.WithTimeout(ctx, MgmtTimeout)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", m.Path)
	if err != nil {
		return nil, nil, err
	}
	_ = c.SetDeadline(m.Clock.Wall().Add(MgmtTimeout))
	return c, bufio.NewReaderSize(c, 4096), nil
}

// Status asks `status 3`.
func (m Mgmt) Status(ctx context.Context) ([]Session, error) {
	c, r, err := m.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("status 3\n")); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	for buf.Len() <= MgmtAnswerMax {
		ln, err := r.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		buf.Write(ln)
		if string(bytes.TrimRight(ln, "\r\n")) == "END" {
			return ParseStatus3(buf.Bytes())
		}
	}
	return nil, ErrMgmtTooBig
}

// Kill ends the sessions of a checked name.
func (m Mgmt) Kill(ctx context.Context, name string) (bool, error) {
	if err := CheckName(name); err != nil {
		return false, err
	}
	c, r, err := m.dial(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("kill " + name + "\n")); err != nil {
		return false, err
	}
	for i := 0; i < 64; i++ {
		ln, err := r.ReadSlice('\n')
		if err != nil {
			return false, err
		}
		if s := string(ln); strings.HasPrefix(s, "SUCCESS:") || strings.HasPrefix(s, "ERROR:") {
			return ParseKill(s)
		}
	}
	return false, ErrMgmt
}
