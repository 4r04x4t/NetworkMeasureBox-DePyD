package runner

import (
	"net"
	"strconv"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

// maxServers bounds the servers of one job (M-04 3.3.2: at most 8, the main one first).
const maxServers = 8

// The schedule (brief M-04a D2): iperf3_interval_min 0 means "every main cycle", whose default is
// hourly; the first cycle waits for the clock and the uplink to settle.
const (
	defaultInterval   = 60 * time.Minute
	defaultFirstDelay = 2 * time.Minute
)

// server is one configured iPerf3 server.
type server struct {
	host string
	port uint16
}

// serversOf is the job's servers (M-04 3.3.2, brief M-04a R2): target_host:target_port, then
// extra_servers, duplicates dropped, at most maxServers. speedconf has checked every value.
func serversOf(c speedconf.Iperf) []server {
	var out []server
	add := func(s server) {
		for _, o := range out {
			if o == s {
				return
			}
		}
		if len(out) < maxServers && s.host != "" && s.port != 0 {
			out = append(out, s)
		}
	}
	if c.TargetHost != "" {
		add(server{host: c.TargetHost, port: portOf(c.TargetPort)})
	}
	for _, hp := range c.ExtraServers {
		if s, ok := parseHostPort(hp); ok {
			add(s)
		}
	}
	return out
}

func portOf(p int64) uint16 {
	if p < 1 || p > 65535 {
		return 0
	}
	return uint16(p) // #nosec G115 -- checked above
}

// parseHostPort reads host:port (speedconf's hostport, IPv6 in brackets).
func parseHostPort(hp string) (server, bool) {
	h, p, err := net.SplitHostPort(hp)
	if err != nil {
		return server{}, false
	}
	n, err := strconv.ParseInt(p, 10, 32)
	if err != nil {
		return server{}, false
	}
	return server{host: h, port: portOf(n)}, portOf(n) != 0
}

// planOf is what to measure (M-04 2.4, O-8): bidir is simultaneous (M-09a refuses it as
// plan_refused, a row says so), else auto_direction; reverse is not read by scheduled runs and
// not by a person's run here either (one model for both). The engine checks the limits and
// refuses, never clamps.
func planOf(c speedconf.Iperf) speed.Plan {
	p := speed.Plan{Protocol: speed.ProtocolTCP, Streams: int(c.Parallel), Duration: time.Duration(c.Duration) * time.Second}
	if c.Protocol == schema.IperfProtocolUDP {
		p.Protocol = speed.ProtocolUDP
	}
	switch {
	case c.Bidir:
		p.Direction = speed.DirectionBidir
	case c.AutoDirection == schema.IperfAutoDirectionDownload:
		p.Direction = speed.DirectionDown
	case c.AutoDirection == schema.IperfAutoDirectionUpload:
		p.Direction = speed.DirectionUp
	default:
		p.Direction = speed.DirectionBoth
	}
	return p
}

// intervalOf is the fixed interval of the schedule (brief M-04a R3, D2).
func intervalOf(s speedconf.Speedtest) time.Duration {
	if s.Iperf3IntervalMin <= 0 {
		return defaultInterval
	}
	return time.Duration(s.Iperf3IntervalMin) * time.Minute
}

// Engine deadlines (M-04 3.1 point 4, brief M-04a D14): per direction the test time and 15 s,
// the 3 s pause before an upload, the 8 s pause and one more upload after a failed one, and 10 s
// for the cleanup; a job ends at most cycleBound after it took the lock.
const (
	directionSlack = 15 * time.Second
	pauseBetween   = 3 * time.Second
	pauseRetry     = 8 * time.Second
	cleanupSlack   = 10 * time.Second
	cycleBound     = 1800 * time.Second
)

// deadlineOf is the longest one server's run may take.
func deadlineOf(p speed.Plan) time.Duration {
	one := p.Duration + p.Omit + directionSlack
	switch p.Direction {
	case speed.DirectionBoth:
		return one + pauseBetween + one + pauseRetry + one + cleanupSlack
	case speed.DirectionUp:
		return one + pauseRetry + one + cleanupSlack
	default:
		return one + cleanupSlack
	}
}

// overshootOf is what may still arrive after the engine stopped at its budget (brief M-04a D9).
func overshootOf(p speed.Plan) uint64 {
	const perStream, fixed = 256 << 10, 1 << 20
	return uint64(max(p.Streams, 1))*perStream + fixed // #nosec G115 -- streams >= 1
}
