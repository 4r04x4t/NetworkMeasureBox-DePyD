package iperf3

import (
	"net"
	"strconv"
	"time"

	"nmb/internal/speed"
)

// maxHostLen is the longest host name (RFC 1035 presentation form).
const maxHostLen = 253

// checkPlan refuses a request outside the limits before any connection, never clamping a value
// (brief M-09 3.2 "Limits sent", fault N14). It returns the reason and a short code of what was
// refused, for the record.
func (e *Engine) checkPlan(req speed.Request) (speed.Reason, string) {
	t, p := req.Target, req.Plan
	if t.Host == "" {
		return speed.ReasonNotConfigured, "no_server"
	}
	checks := []struct {
		bad  bool
		code string
	}{
		{!validHost(t.Host), "host"},
		{t.Port == 0, "port"},
		{t.RangeLast != 0 && t.RangeLast < t.Port, "port_range"},
		{p.Protocol != speed.ProtocolTCP, "protocol_not_in_m09a"},
		{!directionInScope(p.Direction), "direction_not_in_m09a"},
		{p.Streams < 1 || p.Streams > e.limits.MaxStreams, "streams"},
		{p.Duration < time.Second || p.Duration > e.limits.MaxDuration || p.Duration%time.Second != 0, "duration"},
		{p.Omit != 0, "omit"},
	}
	for _, c := range checks {
		if c.bad {
			return speed.ReasonPlanRefused, c.code
		}
	}
	return "", ""
}

// directionInScope: download, upload and both are M-09a's; bidir and UDP follow (notes D6).
func directionInScope(d speed.Direction) bool {
	return d == speed.DirectionDown || d == speed.DirectionUp || d == speed.DirectionBoth
}

// validHost is brief M-09's host type: letters, digits, '.', '-', ':' (IPv6 literals), at most
// 253 characters, not starting with '-' (no option injection: there is no command at all, but
// the rule is the same on every surface).
func validHost(h string) bool {
	if h == "" || len(h) > maxHostLen || h[0] == '-' {
		return false
	}
	for _, c := range []byte(h) {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == ':'
		if !ok {
			return false
		}
	}
	return true
}

// address is host:port as the dialer takes it (IPv6 literals in brackets).
func address(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}
