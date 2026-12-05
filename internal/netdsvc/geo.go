//go:build !router

package netdsvc

import (
	"context"
	"net/http"
	"time"

	"nmb/internal/netd/geoip"
)

// geoAgent names the box to the lookup service without a version or an address.
const geoAgent = "NetworkMeasureBox"

// newGeo is the lookup cache over the system's trust store; no proxy, no redirect.
func newGeo() *geoip.Cache {
	hc := &http.Client{Timeout: geoip.Wait, Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: geoip.Wait},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &geoip.Cache{Now: time.Now, Fetch: func(ctx context.Context) (geoip.Info, error) {
		return geoip.Lookup(ctx, hc, geoAgent)
	}}
}
