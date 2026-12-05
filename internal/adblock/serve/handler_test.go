//go:build !router

package serve

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/adblock/cache"
	"nmb/internal/adblock/match"
	"nmb/internal/adblock/upstream"
	"nmb/internal/adblock/wire"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

type fakeUp struct {
	asked []upstream.Question
	err   error
	ad    bool
}

func (f *fakeUp) Forward(_ context.Context, q upstream.Question) (*dns.Msg, error) {
	f.asked = append(f.asked, q)
	if f.err != nil {
		return nil, f.err
	}
	r := new(dns.Msg)
	r.SetQuestion(q.Name, q.Type)
	r.Response, r.Id, r.AuthenticatedData = true, 999, f.ad
	r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: 1, Ttl: 60}, A: net.IPv4(192, 0, 2, 9)}}
	return r, nil
}

func newHandler() (*Handler, *fakeUp, *clock.FakeClock) {
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	up := &fakeUp{}
	h := &Handler{Clock: clk, Cache: &cache.Cache{Clock: clk, MaxTTL: time.Minute}, Up: up, Stats: &Stats{}}
	h.Policy.Store(&Policy{Blocking: true, Rules: &match.Rules{List: match.Build([]string{"ads.example.com"})}})
	return h, up, clk
}

func ask(t *testing.T, h *Handler, name string, edit func(*dns.Msg)) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeA)
	m.Id = 4242
	if edit != nil {
		edit(m)
	}
	raw, _ := m.Pack()
	out := h.Answer(context.Background(), raw, false)
	r := new(dns.Msg)
	if out == nil || r.Unpack(out) != nil {
		t.Fatalf("no answer to %s", name)
	}
	if r.Id != 4242 || r.Question[0].Name != name {
		t.Fatalf("not the client's id or question: %d %s", r.Id, r.Question[0].Name)
	}
	return r
}

// T-N12-02 with the pipeline: blocked, forwarded with the client's ID and question case, cached,
// AD only when asked, off and pause forward.
func TestPipeline(t *testing.T) {
	h, up, clk := newHandler()
	if r := ask(t, h, "X.Ads.Example.com.", nil); len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "0.0.0.0" || len(up.asked) != 0 {
		t.Fatalf("not blocked: %v", r)
	}
	up.ad = true
	if r := ask(t, h, "WWW.Example.com.", nil); r.Answer[0].(*dns.A).A.String() != "192.0.2.9" || r.AuthenticatedData {
		t.Fatalf("forwarded %v", r)
	}
	if r := ask(t, h, "www.example.com.", nil); len(up.asked) != 1 || r.Answer[0].Header().Ttl != 60 {
		t.Fatal("cache not used")
	}
	if r := ask(t, h, "dnssec.example.com.", func(m *dns.Msg) { m.SetEdns0(1232, true) }); !r.AuthenticatedData {
		t.Fatal("AD dropped for a DO query")
	}
	h.Policy.Store(&Policy{Blocking: true, PausedTo: clk.Mono().Add(time.Minute), Rules: h.Policy.Load().Rules})
	if r := ask(t, h, "ads.example.com.", nil); r.Answer[0].(*dns.A).A.String() != "192.0.2.9" {
		t.Fatal("blocked while paused")
	}
	clk.Advance(2 * time.Minute)
	if r := ask(t, h, "ads.example.com.", func(m *dns.Msg) { m.Id = 4242 }); r.Answer[0].(*dns.A).A.String() != "0.0.0.0" {
		t.Fatal("not blocked after the pause")
	}
	c := h.Stats.Snapshot()
	if c.Queries != 6 || c.Blocked != 2 || c.Cached != 1 || c.Forwarded != 3 {
		t.Fatalf("counts %+v", c)
	}
}

// N12-R5: no upstream answers: SERVFAIL with EDE 23 (with EDNS), never silence.
func TestServfail(t *testing.T) {
	h, up, _ := newHandler()
	up.err = errors.New("down")
	r := ask(t, h, "www.example.net.", func(m *dns.Msg) { m.SetEdns0(1232, false) })
	if r.Rcode != dns.RcodeServerFailure || r.IsEdns0() == nil || r.IsEdns0().Option[0].(*dns.EDNS0_EDE).InfoCode != dns.ExtendedErrorCodeNetworkError {
		t.Fatalf("%v", r)
	}
	if h.Stats.Snapshot().Failed != 1 {
		t.Fatal("not counted")
	}
}

// Special-use names never reach the upstream (T-N12-33, short form).
func TestSpecialNotForwarded(t *testing.T) {
	h, up, _ := newHandler()
	h.Policy.Store(&Policy{Special: specialOn})
	ask(t, h, "printer.", nil)
	ask(t, h, "4.3.2.10.in-addr.arpa.", nil)
	if len(up.asked) != 0 {
		t.Fatalf("forwarded %v", up.asked)
	}
}

var specialOn = wire.SpecialRules{PlainNames: true}
