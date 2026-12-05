//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/adblock/upstream"
	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// ADB-LISTS on the resolver path: a LAN client in its own namespace is blocked by a deny pattern,
// let through by a never-block name that a deny name and pattern also cover, and the query log
// names it by its anonymous code, never its address.
func TestOwnRulesInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, isp := b.Node("box"), b.Node("cl"), b.Node("isp")
		lanIP, _, ispIP := topology(b, box, cl, isp)
		defer resolverIn(t, isp, ispIP)()
		dir := t.TempDir()
		s := New(nmbclock.New(nil, nil), Store{Dir: dir})
		s.LANPath = filepath.Join(dir, "lan.json")
		s.pool.Exchange = func(ctx context.Context, to netip.AddrPort, q upstream.Question, dl func(time.Duration) time.Time) (a *dns.Msg, err error) {
			err = box.Do(func() (e error) { a, e = upstream.Exchange(ctx, to, q, dl); return e })
			return a, err
		}
		s.pool.Set([]netip.AddrPort{netip.AddrPortFrom(ispIP, 53)}, nil)
		s.Resolver = func() []netip.Addr { return []netip.Addr{ispIP} }
		s.mu.Lock()
		s.st = State{Format: stateFormat, Blocking: true}
		s.mu.Unlock()
		yes := true
		for _, r := range []Request{{Verb: "rules.set", Kind: "deny", Name: "example.net", Enabled: &yes},
			{Verb: "rules.set", Kind: "deny_regex", Name: `^(ads|keep)\.`, Enabled: &yes}, {Verb: "rules.set", Kind: "allow", Name: "*.keep.example.net", Enabled: &yes}} {
			if rep := s.Call(r); !rep.OK {
				t.Fatalf("%+v: %+v", r, rep)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); s.ls.close(); s.closeSegs() }()
		raw, _ := json.Marshal(LAN{Link: "lan0", Addr: netip.PrefixFrom(lanIP, 24).String()})
		if err := os.WriteFile(s.LANPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = box.Do(func() error { s.followLAN(ctx); return nil })
		lan := netip.AddrPortFrom(lanIP, 53)
		if a := askIn(t, cl, lan, "ads.example.org.", false); a == nil || a.Answer[0].(*dns.A).A.String() != "0.0.0.0" {
			t.Fatalf("pattern did not block: %v", a)
		}
		if a := askIn(t, cl, lan, "keep.example.net.", true); a == nil || a.Answer[0].(*dns.A).A.String() != "192.0.2.7" {
			t.Fatalf("never-block did not win: %v", a)
		}
		log := s.Call(Request{Verb: "querylog"}).QueryLog
		if len(log) != 2 || log[0].Why != "allow" || log[1].Why != "deny_regex" || log[0].Client != s.h.Query.ClientCode(reserved.IPv4(reserved.BlockISP, 50)) || log[0].Client == "" {
			t.Fatalf("log: %+v", log)
		}
	})
}
