//go:build !router

package cloudflare

import (
	"context"
	"time"
)

// watchEvery is how often the stall watch looks at the streams.
const watchEvery = time.Second

// watch ends a connection on which no byte was read (download) or acknowledged (upload) for
// stallTimeout (brief 4.2): its blocked read or write returns a timeout, which the stream
// records as a drop of class "stall" and reconnects as for any other drop.
func (r *run) watch(ctx context.Context, streams []*stream) {
	for r.req.Clock.Sleep(ctx, watchEvery) == nil {
		now := r.req.Clock.Mono()
		for _, st := range streams {
			d := st.delivered()
			st.mu.Lock()
			switch {
			case st.movedAt.IsZero() || d != st.moved:
				st.moved, st.movedAt = d, now
			case st.cur != nil && now.Sub(st.movedAt) >= stallTimeout:
				unblock(st.cur.raw)
				st.movedAt = now
			}
			st.mu.Unlock()
		}
	}
}
