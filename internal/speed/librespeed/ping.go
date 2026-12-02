package librespeed

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"sort"
	"strings"
	"time"

	"nmb/internal/speed/plainhttp"
)

// ping takes pingCount+1 HTTP pings on one connection; the first (handshake) is dropped
// (worker and CLI agree). A failure keeps the samples so far.
func (r *run) ping(ctx context.Context, ch choice) {
	c, err := r.e.dial(ctx, r.req, ch.srv, ch.https)
	if err != nil {
		r.rec.PingReason = string(reasonOf(err))
		return
	}
	defer c.close()
	var samples []time.Duration
	for i := 0; i <= pingCount; i++ {
		d, err := r.pingOnce(ctx, c, ch.srv)
		if err != nil {
			r.rec.PingReason = string(reasonOf(err))
			break
		}
		if i > 0 {
			samples = append(samples, d)
		}
	}
	r.rec.PingSamplesMs = make([]float64, 0, len(samples))
	for _, d := range samples {
		r.rec.PingSamplesMs = append(r.rec.PingSamplesMs, ms(d))
	}
	r.rec.PingUs, r.rec.JitterUs = pingStats(samples)
	if j, ok := smoothedJitter(samples); ok {
		r.rec.SmoothedJitterUs = &j
	}
}

// pingStats is the median and the mean absolute difference of consecutive samples (brief M-17 2,
// KF-0126: jitter only from two samples); nil when not measured.
func pingStats(s []time.Duration) (median, jitter *int64) {
	if len(s) == 0 {
		return nil, nil
	}
	sorted := append([]time.Duration(nil), s...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
	m := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		m = (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
	}
	mu := m.Microseconds()
	median = &mu
	if len(s) < 2 {
		return median, nil
	}
	var sum time.Duration
	for i := 1; i < len(s); i++ {
		sum += (s[i] - s[i-1]).Abs()
	}
	j := (sum / time.Duration(len(s)-1)).Microseconds()
	return median, &j
}

// smoothedJitter is LibreSpeed's worker jitter (record only): 0.2/0.8 smoothing of the
// consecutive difference, 0.3/0.7 when the difference is larger than the jitter so far.
func smoothedJitter(s []time.Duration) (int64, bool) {
	if len(s) < 2 {
		return 0, false
	}
	var j float64
	for i := 1; i < len(s); i++ {
		d := float64((s[i] - s[i-1]).Abs().Microseconds())
		switch {
		case i == 1:
			j = d
		case d > j:
			j = j*0.3 + d*0.7
		default:
			j = j*0.8 + d*0.2
		}
	}
	return int64(j), true
}

// maxGetIP bounds the getIP.php answer.
const maxGetIP = 4 << 10

// getIP asks getIP.php for the client address, only when the owner turned it on (Q6).
func (r *run) getIP(ctx context.Context, ch choice) {
	if !r.e.cfg.GetIP {
		return
	}
	c, err := r.e.dial(ctx, r.req, ch.srv, ch.https)
	if err != nil {
		return
	}
	defer c.close()
	if c.send("GET", ch.srv.target(ch.srv.GetIP)+"?isp=false", 0) != nil {
		return
	}
	h, err := c.head(ctx)
	if err != nil {
		return
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits()), maxGetIP+1))
	r.account(int(n), true)
	if err != nil || n > maxGetIP {
		return
	}
	if a, ok := ParseGetIP(buf.Bytes()); ok {
		r.rec.ClientIP = a.String()
	}
}

// ParseGetIP reads getIP.php's JSON: processedString holds the address, optionally followed by
// " - <ISP>"; only a valid address is taken. rawIspInfo is ignored.
func ParseGetIP(b []byte) (netip.Addr, bool) {
	if len(b) > maxGetIP {
		return netip.Addr{}, false
	}
	var v struct {
		Processed string `json:"processedString"`
	}
	if json.Unmarshal(b, &v) != nil {
		return netip.Addr{}, false
	}
	s, _, _ := strings.Cut(v.Processed, " ")
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}
