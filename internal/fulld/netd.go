//go:build !router

package fulld

import (
	"context"
	"net"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/status"
)

// netdMembers are the record's members from nmb-netd.service (brief N-01 5.7): nmbd holds no
// capability, the network daemon does the writes and answers "status" over its socket. Without
// the service the record says netd_state = unreachable and nothing else.
func netdMembers(ctx context.Context, dial netdsvc.Dial, clk clock.Clock) []status.Member {
	st, err := netdsvc.Read(ctx, dial, clk)
	if err != nil {
		return []status.Member{{Name: "netd_state", Value: "unreachable"}}
	}
	removed := int64(min(st.Removed, maxFigure))
	out := []status.Member{{Name: "netd_state", Value: "ok"},
		{Name: "netd_tune_profile", Value: st.Tune.Profile}, {Name: "netd_tune_changed", Value: int64(st.Tune.Changed)},
		{Name: "netd_tune_failed", Value: int64(len(st.Tune.Failed))},
		{Name: "netd_linkdown_fallback", Value: st.Tune.LinkdownFallback},
		{Name: "netd_measuring_state", Value: st.Measuring.State}, {Name: "netd_measuring_reason", Value: st.Measuring.Reason},
		{Name: "netd_dead_routes", Value: int64(len(st.Dead))}, {Name: "netd_routes_removed", Value: removed},
		{Name: "netd_resolver", Value: st.Resolver}}
	if fw := st.Firewall; fw != nil {
		out = append(out, status.Member{Name: "netd_fw_state", Value: fw.State},
			status.Member{Name: "netd_fw_reason", Value: fw.Reason},
			status.Member{Name: "netd_fw_rules", Value: int64(fw.Rules)},
			status.Member{Name: "netd_fw_owner_links", Value: sanitize(strings.Join(fw.OwnerLinks, ","))})
		out = append(out, floodMembers(fw.Flood)...)
	}
	out = append(out, failoverMembers(st.Uplinks)...)
	if st.Measuring.Link != "" {
		out = append(out, status.Member{Name: "netd_measuring_link", Value: sanitize(st.Measuring.Link)},
			status.Member{Name: "netd_measuring_class", Value: sanitize(st.Measuring.Class)})
	}
	if len(st.Dead) > 0 {
		names := make([]string, 0, len(st.Dead))
		for _, d := range st.Dead {
			names = append(names, sanitize(d.Link))
		}
		out = append(out, status.Member{Name: "netd_dead_links", Value: strings.Join(names, ",")})
	}
	return out
}

// netdDial opens nmb-netd.service's socket.
func netdDial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", netdsvc.SocketPath)
}

// withNetd is the record's network members: the daemon's own watcher, then nmb-netd's.
func (n *netState) withNetd(dial netdsvc.Dial, clk clock.Clock) func() []status.Member {
	return func() []status.Member {
		return append(n.members(), netdMembers(context.Background(), dial, clk)...)
	}
}
