//go:build !router

package cloudflare

import (
	"context"
	"time"
)

// watchEvery is how often the stall watch looks at the streams.
const watchEvery = time.Second

// watch ends a connection on which no byte moved for stallTimeout (brief 4.2): its blocked
// read or write returns a timeout, which the stream records as a drop of class "stall"
// (uncovered from its last progress) and reconnects as for any other drop.
func (r *run) watch(ctx context.Context, streams []*stream) {
	for r.req.Clock.Sleep(ctx, watchEvery) == nil {
		now := r.req.Clock.Mono()
		for _, st := range streams {
			st.mu.Lock()
			if st.cur != nil && !st.lastProg.IsZero() && now.Sub(st.lastProg) >= stallTimeout {
				unblock(st.cur.raw)
			}
			st.mu.Unlock()
		}
	}
}
