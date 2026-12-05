//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"nmb/internal/testbed/tier"
	"runtime"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/pppoe"
	wanplan "nmb/internal/netd/wan"
	"nmb/platform/linux/rtnl"
)

// wanW records the WAN writes.
type wanW struct{ ops []string }

func (w *wanW) AddrLease(_ context.Context, idx int32, p netip.Prefix, valid, _ uint32) error {
	w.ops = append(w.ops, fmt.Sprintf("addr %d %v %d", idx, p, valid))
	return nil
}
func (w *wanW) AddrDel(_ context.Context, idx int32, p netip.Prefix) error {
	w.ops = append(w.ops, fmt.Sprintf("del %d %v", idx, p))
	return nil
}
func (w *wanW) RouteReplace(_ context.Context, r rtnl.Route) error {
	w.ops = append(w.ops, fmt.Sprintf("route %v via %v dev %d table %d metric %d", r.Dst, r.Gateway, r.Link, r.Table, r.Metric))
	return nil
}
func (w *wanW) RouteDelete(_ context.Context, r rtnl.Route, foreign bool) error {
	w.ops = append(w.ops, fmt.Sprintf("unroute %v via %v %v", r.Dst, r.Gateway, foreign))
	return nil
}
func (w *wanW) LinkSetUp(_ context.Context, idx int32, up bool) error {
	w.ops = append(w.ops, fmt.Sprintf("up %d %v", idx, up))
	return nil
}
func (w *wanW) LinkSetMTU(_ context.Context, idx int32, mtu uint32) error {
	w.ops = append(w.ops, fmt.Sprintf("mtu %d %d", idx, mtu))
	return nil
}

// An up PPPoE session sets the link's MTU, brings it up, sets the address and the default route
// through the link without a gateway; down removes them.
func TestPPPHost(t *testing.T) {
	w := &wanW{}
	h := pppHost{w: w, index: func(name string) (int32, error) {
		if name != "nmbppp0" {
			return 0, errors.New("no link")
		}
		return 9, nil
	}}
	u := pppoe.Up{Local: netip.MustParseAddr("198.51.100.2"), Peer: netip.MustParseAddr("198.51.100.1"), MRU: 1492}
	if err := h.Up(context.Background(), "nmbppp0", u); err != nil {
		t.Fatal(err)
	}
	h.Down(context.Background(), "nmbppp0", u)
	h.Down(context.Background(), "gone", u)
	want := "[mtu 9 1492 up 9 true addr 9 198.51.100.2/32 4294967295 route 0.0.0.0/0 via invalid IP dev 9 table 254 metric 0 unroute 0.0.0.0/0 via invalid IP false del 9 198.51.100.2/32]"
	if got := fmt.Sprint(w.ops); got != want {
		t.Fatal(got)
	}
}

// A PPPoE plan runs the client (here without a socket: it waits and tries again), the status
// names its state and never the account; leaving stops it.
func TestWANPPPoE(t *testing.T) {
	s := &rtnl.Snapshot{Links: map[int32]rtnl.Link{4: {Index: 4, Name: "wan0", MAC: net.HardwareAddr{2, 0, 0, 0, 0, 4}}}}
	a := &applier{wanW: &wanW{}, clk: nmbclock.New(nil, nil),
		wanPlan: func() (wanplan.Config, error) {
			return wanplan.Load(map[string]string{"wan_proto": "pppoe", "pppoe_user": "user@isp", "pppoe_password": "Pa55word"})
		},
		wanPPP: &PPPoEParts{Disc: func(string) (pppoe.DiscConn, error) { return nil, errors.New("no socket") }}}
	a.startWAN(context.Background(), s, "wan0")
	for hung := tier.RealDeadline(t, 10*time.Second); hung.Err() == nil; runtime.Gosched() {
		if st := a.wanStatus(); st.PPPoE != nil && st.PPPoE.State == "waiting" {
			break
		}
	}
	st := a.wanStatus()
	b, _ := json.Marshal(st)
	if st.State != "pppoe_waiting" || st.PPPoE.Code != "discovery_socket" || strings.Contains(string(b)+a.wan.key, "Pa55word") || strings.Contains(string(b)+a.wan.key, "user@isp") {
		t.Fatalf("%s %s", b, a.wan.key)
	}
	a.stopWAN(context.Background())
	if a.wanStatus() != nil {
		t.Fatal("not stopped")
	}
}

// The static plan sets the address forever and the default route of metric 0 in main; leaving
// removes both; a bad plan, PPPoE and a socket that cannot be opened touch nothing.
func TestWANPlans(t *testing.T) {
	s := &rtnl.Snapshot{Links: map[int32]rtnl.Link{4: {Index: 4, Name: "wan0", MAC: net.HardwareAddr{2, 0, 0, 0, 0, 4}}}}
	ctx := context.Background()
	w := &wanW{}
	var plan wanplan.Config
	var planErr error
	a := &applier{wanPlan: func() (wanplan.Config, error) { return plan, planErr }, wanW: w,
		wanOpen: func(string) (dhcpc.Conn, error) { return nil, errors.New("no socket") }}
	plan = wanplan.Config{Proto: wanplan.Static, Addr: netip.MustParsePrefix("192.0.2.10/24"), Gateway: netip.MustParseAddr("192.0.2.1")}
	a.startWAN(ctx, s, "wan0")
	a.startWAN(ctx, s, "wan0") // the same plan: nothing again
	if st := a.wanStatus(); st.State != "static" || st.Link != "wan0" {
		t.Fatalf("%+v", st)
	}
	a.stopWAN(ctx)
	want := "[addr 4 192.0.2.10/24 4294967295 route 0.0.0.0/0 via 192.0.2.1 dev 4 table 254 metric 0 unroute 0.0.0.0/0 via 192.0.2.1 false del 4 192.0.2.10/24]"
	if got := fmt.Sprint(w.ops); got != want || a.wanStatus() != nil {
		t.Fatalf("%s", got)
	}
	w.ops = nil
	for _, c := range []struct {
		cfg   wanplan.Config
		err   error
		state string
	}{{wanplan.Config{}, errors.New("bad"), "plan_invalid"}, {wanplan.Config{Proto: wanplan.PPPoE}, nil, "not_built"},
		{wanplan.Config{Proto: wanplan.DHCP}, nil, "failed"}} {
		plan, planErr = c.cfg, c.err
		a.startWAN(ctx, s, "wan0")
		if st := a.wanStatus(); st.State != c.state {
			t.Errorf("%+v: %+v", c, st)
		}
	}
	if len(w.ops) != 0 {
		t.Fatalf("written: %v", w.ops)
	}
}
