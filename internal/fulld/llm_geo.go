//go:build !router

package fulld

import (
	"context"
	"net/http"
	"time"

	"nmb/internal/netd/geoip"
	"nmb/platform/linux/nl80211"
)

// newLLMGeo is the summary's public-address lookup, kept an hour (one ask per hour at most).
func newLLMGeo() *geoip.Cache {
	hc := &http.Client{Timeout: geoip.Wait, Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: geoip.Wait},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &geoip.Cache{Now: time.Now, Fetch: func(ctx context.Context) (geoip.Info, error) {
		return geoip.Lookup(ctx, hc, "NetworkMeasureBox")
	}}
}

// kernelReg reads the kernel's regulatory domain over nl80211 (no iw, no privilege).
func kernelReg(ctx context.Context) (geoip.Reg, error) {
	b, err := nl80211.Open(ctx)
	if err != nil {
		return geoip.Reg{}, err
	}
	defer func() { _ = b.Close() }()
	r, err := b.RegDomain(ctx)
	if err != nil {
		return geoip.Reg{}, err
	}
	return geoip.Reg{Country: r.Country, Rule: r.DFS}, nil
}
