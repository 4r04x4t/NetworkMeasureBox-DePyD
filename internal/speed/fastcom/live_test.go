//go:build !router && fastcomlive

package fastcom

import (
	"context"
	"crypto/rand"
	"net"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
)

// TestLive is one real run against fast.com (go test -tags fastcomlive -run TestLive -v). It is
// never part of the hermetic suite. The figures are logged; the record carries no token or query.
func TestLive(t *testing.T) {
	e, err := New(Deps{Random: func(b []byte) error { _, err := cryptoRead(b); return err },
		Version: "NetworkMeasureBox/dev (M-07 live check)"}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	var d net.Dialer
	req := speed.Request{Dial: d.DialContext, Clock: nmbclock.New(nil, nil),
		Budget: speed.Budget{Decided: true, Unlimited: true}, Trigger: speed.TriggerPerson}
	res, err := e.Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("reason=%q down_bps=%v up_bps=%v usage=%+v refused=%+v", res.Reason, deref(res.DownBps),
		deref(res.UpBps), res.Usage, res.Refused)
	t.Logf("raw_json=%s", res.RawJSON)
}

func deref(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func cryptoRead(b []byte) (int, error) { return rand.Read(b) }
