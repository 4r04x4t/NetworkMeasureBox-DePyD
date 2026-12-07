package brokered

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nmb/internal/fetchspool"
	"nmb/internal/speed"
)

// fake answers GETs from a map and counts with a fixed rate (bytes per centisecond).
type fake struct {
	ans    map[string]string
	rate   int64
	counts []string
	err    error
}

func (f *fake) Do(_ context.Context, r fetchspool.Request) ([]byte, error) {
	a, ok := f.ans[r.Host+r.Path]
	if !ok {
		return nil, fetchspool.ErrFetch
	}
	return []byte(a), nil
}

func (f *fake) Count(_ context.Context, host, path string, limit int) (fetchspool.Counted, error) {
	f.counts = append(f.counts, host+path)
	if f.err != nil {
		return fetchspool.Counted{}, f.err
	}
	return fetchspool.Counted{Bytes: int64(limit), Centis: max(1, int64(limit)/f.rate)}, nil
}

const api = `{"client":{"ip":"192.0.2.1","location":{"city":"X","country":"HU"}},"targets":[{"url":"https://ipv4-c001-bud001-x-isp.1.oca.nflxvideo.net/speedtest?c=hu&n=1&v=3&e=17&t=AbC","location":{"city":"Budapest","country":"HU"}}]}`

func fastFake() *fake {
	return &fake{rate: 1 << 14, ans: map[string]string{
		"fast.com/":              `<script src="/app-0bffe1.js"></script>`,
		"fast.com/app-0bffe1.js": `x={token:"YXNkZmFzZGxmbnNkYWZoYXNkZmhrYWxm",urlCount:5}`,
		"api.fast.com/netflix/speedtest/v2?https=true&token=YXNkZmFzZGxmbnNkYWZoYXNkZmhrYWxm&urlCount=1": api,
	}}
}

func TestFastcomFlow(t *testing.T) {
	f := fastFake()
	res, err := NewFastcom(f).Run(context.Background(), speed.Request{})
	if err != nil || res.Reason != "" || res.DownBps == nil {
		t.Fatalf("%+v %v", res, err)
	}
	if res.ServerName != "fast.com (Netflix)" || res.ServerLocation != "Budapest, HU" {
		t.Fatalf("server %q %q", res.ServerName, res.ServerLocation)
	}
	if len(f.counts) != 2 || !strings.HasPrefix(f.counts[0], "ipv4-c001-bud001-x-isp.1.oca.nflxvideo.net/speedtest/range/0-1048575?c=hu") {
		t.Fatalf("counts %v", f.counts)
	}
	if strings.Contains(string(res.RawJSON), "192.0.2.1") || !strings.Contains(string(res.RawJSON), Precision) {
		t.Fatalf("record %s", res.RawJSON)
	}
	// 1<<14 bytes a centisecond is 13.1 Mbit/s
	if *res.DownBps < 13e6 || *res.DownBps > 13.2e6 {
		t.Fatalf("rate %f", *res.DownBps)
	}
}

func TestCloudflareColoAndBudget(t *testing.T) {
	f := &fake{rate: 1 << 16, ans: map[string]string{"speed.cloudflare.com/cdn-cgi/trace": "fl=1\ncolo=BUD\nip=192.0.2.1\n"}}
	res, _ := NewCloudflare(f).Run(context.Background(), speed.Request{Budget: speed.Budget{Decided: true, MaxBytes: 3 << 20}})
	if res.ServerName != "Cloudflare" || res.ServerLocation != "BUD" || res.Usage.BytesDown != 3<<20 {
		t.Fatalf("%+v", res)
	}
	if f.counts[1] != "speed.cloudflare.com/__down?bytes=2097152" {
		t.Fatalf("counts %v", f.counts)
	}
}

func TestRefusedAnswers(t *testing.T) {
	bad := []string{
		`{"targets":[{"url":"http://a.1.oca.nflxvideo.net/speedtest?x=1"}]}`,
		`{"targets":[{"url":"https://evil.example/speedtest?x=1"}]}`,
		`{"targets":[{"url":"https://a.1.oca.nflxvideo.net:8443/speedtest"}]}`,
		`{"targets":[{"url":"https://a.1.oca.nflxvideo.net/other"}]}`,
		`{"targets":[]}`,
		`nope`,
	}
	for _, b := range bad {
		if _, err := fastTarget([]byte(b)); !errors.Is(err, errFormat) {
			t.Errorf("%s accepted", b)
		}
	}
	f := fastFake()
	f.ans["fast.com/"] = `<script src="/app-../../x.js">`
	if res, _ := NewFastcom(f).Run(context.Background(), speed.Request{}); res.Reason != speed.ReasonProtocolError {
		t.Errorf("bad script name: %v", res.Reason)
	}
	f = fastFake()
	f.err = fetchspool.ErrLate
	if res, _ := NewFastcom(f).Run(context.Background(), speed.Request{}); res.Reason != speed.ReasonTimeout || res.DownBps != nil {
		t.Errorf("late: %+v", res)
	}
	// RTFIX1: the broker's own memory floor and a stop are memory_low and cancelled
	for err, want := range map[error]speed.Reason{fetchspool.ErrMemory: speed.ReasonMemoryLow, fetchspool.ErrStopped: speed.ReasonCancelled} {
		f = fastFake()
		f.err = err
		if res, _ := NewFastcom(f).Run(context.Background(), speed.Request{}); res.Reason != want || res.DownBps != nil {
			t.Errorf("%v: %+v", err, res)
		}
	}
}
