package fulld

import (
	"strings"

	"nmb/internal/clock"
	"nmb/internal/trace"
	"nmb/internal/web/api/traceroute"
	"nmb/internal/web/server"
)

// newTrace is the traceroute (package G3a): datagram probers that need no capability (the
// ICMP one only the daemon's group in net.ipv4.ping_group_range, as the probe) and the system
// resolver, behind the owner's area.
func newTrace(clk clock.Clock) (*trace.Service, *traceroute.Area, error) {
	svc, err := trace.New(clk, trace.LinuxOpener(clk), trace.NetResolver())
	if err != nil {
		return nil, nil, err
	}
	a, err := traceroute.New(svc)
	if err != nil {
		return nil, nil, err
	}
	return svc, a, nil
}

// jobKinds is the server's one job store over the areas' stores, by the kind before an id's
// last '-'.
type jobKinds map[string]server.Jobs

func (k jobKinds) Job(id string) (server.Job, bool) {
	i := strings.LastIndexByte(id, '-')
	if i < 0 {
		return server.Job{}, false
	}
	j, ok := k[id[:i]]
	if !ok {
		return server.Job{}, false
	}
	return j.Job(id)
}
