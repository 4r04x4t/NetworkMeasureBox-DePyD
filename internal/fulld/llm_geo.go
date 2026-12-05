//go:build !router

package fulld

import (
	"context"
	"errors"
	"net/http"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/geoip"
	"nmb/internal/netdsvc"
)

// newLLMGeo is the summary's public-address lookup, kept an hour (one ask per hour at most).
func newLLMGeo() *geoip.Cache {
	hc := &http.Client{Timeout: geoip.Wait, Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: geoip.Wait},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &geoip.Cache{Now: time.Now, Fetch: func(ctx context.Context) (geoip.Info, error) {
		return geoip.Lookup(ctx, hc, "NetworkMeasureBox")
	}}
}

// kernelReg asks nmb-netd for the kernel's regulatory domain (nmbd's sandbox has no
// NETLINK_GENERIC socket).
func kernelReg(dial netdsvc.Dial, clk clock.Clock) func(ctx context.Context) (geoip.Reg, error) {
	return func(ctx context.Context) (geoip.Reg, error) {
		st, err := netdsvc.CallWifi(ctx, dial, clk)
		if err != nil {
			return geoip.Reg{}, err
		}
		if st.Reg == nil {
			return geoip.Reg{}, errors.New("nmb-netd did not read the regulatory domain")
		}
		return geoip.Reg{Country: st.Reg.Country, Rule: st.Reg.DFS}, nil
	}
}
