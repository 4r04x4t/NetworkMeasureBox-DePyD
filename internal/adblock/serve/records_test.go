//go:build !router

package serve

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/miekg/dns"

	"nmb/internal/adblock/match"
)

func askFrom(t *testing.T, h *Handler, name string, qt uint16, from netip.Addr) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(name, qt)
	raw, _ := m.Pack()
	out := h.AnswerFrom(context.Background(), raw, false, from)
	r := new(dns.Msg)
	if err := r.Unpack(out); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	return r
}

// G4-REC: a local record answers the owner's segments only; a guest or unknown source goes on
// to the upstream as if there were no record; another type is NODATA.
func TestLocalRecords(t *testing.T) {
	h, up, _ := newHandler()
	owner := netip.MustParsePrefix("198.51.100.0/24")
	h.Owner = owner.Contains
	h.Policy.Store(&Policy{Blocking: true, Rules: &match.Rules{List: match.Build([]string{"nas.test.example"})},
		Records: Records{"nas.test.example.": {netip.MustParseAddr("198.51.100.5"), netip.MustParseAddr("2001:db8::5")}}})
	r := askFrom(t, h, "NAS.test.example.", dns.TypeA, netip.MustParseAddr("198.51.100.20"))
	if len(r.Answer) != 1 || !r.Authoritative || r.Answer[0].(*dns.A).A.String() != "198.51.100.5" || r.Answer[0].Header().Ttl != RecordTTL {
		t.Fatalf("owner A: %v", r)
	}
	if r := askFrom(t, h, "nas.test.example.", dns.TypeAAAA, netip.MustParseAddr("198.51.100.20")); len(r.Answer) != 1 {
		t.Fatalf("owner AAAA: %v", r)
	}
	if r := askFrom(t, h, "nas.test.example.", dns.TypeTXT, netip.MustParseAddr("198.51.100.20")); len(r.Answer) != 0 || r.Rcode != dns.RcodeSuccess {
		t.Fatalf("NODATA: %v", r)
	}
	if len(up.asked) != 0 {
		t.Fatal("a local name went upstream")
	}
	for _, from := range []netip.Addr{netip.MustParseAddr("203.0.113.7"), {}} {
		r := askFrom(t, h, "nas.test.example.", dns.TypeA, from)
		for _, rr := range r.Answer {
			if strings.Contains(rr.String(), "198.51.100.5") {
				t.Fatalf("%v saw the record", from)
			}
		}
	}
	h.Owner = nil
	if r := askFrom(t, h, "nas.test.example.", dns.TypeA, netip.MustParseAddr("198.51.100.20")); len(r.Answer) == 1 && r.Answer[0].(*dns.A).A.String() == "198.51.100.5" {
		t.Fatal("no owner check: must fail closed")
	}
}
