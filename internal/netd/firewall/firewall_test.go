package firewall

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

func TestMain(m *testing.M) { host.Main(m) }

func snap() *rtnl.Snapshot {
	return &rtnl.Snapshot{
		Links: map[int32]rtnl.Link{1: {Index: 1, Name: "lo", ARPType: arphrdLoopback}, 2: {Index: 2, Name: "eth0", ARPType: 1},
			3: {Index: 3, Name: "docker0", Kind: "bridge", ARPType: 1}, 4: {Index: 4, Name: "wg0", Kind: "wireguard"},
			5: {Index: 5, Name: "bad name", ARPType: 1}},
		Addrs:  []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.0.2.10/24")}},
		Routes: []rtnl.Route{{Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"), Link: 2}},
	}
}

// T-ROLE-1: one role per link from kernel facts; a bad name is unknown.
func TestRoles(t *testing.T) {
	want := map[string]string{"lo": RoleLoopback, "eth0": RoleUplink, "docker0": RoleForeign, "wg0": RoleUnknown, "bad name": RoleUnknown}
	for _, l := range Roles(snap()) {
		if want[l.Name] != l.Role {
			t.Errorf("%s: %s", l.Name, l.Role)
		}
	}
}

// The model: owner ports on the owner's link only; foreign links lose NMB's ports; a bad name
// is never rendered; every chain ends in drop (5.2.2 rule 16).
func TestModel(t *testing.T) {
	txt := ""
	for _, tb := range Model(Roles(snap()), []string{"eth0"}) {
		txt += nft.Text(tb)
	}
	for _, want := range []string{`iifname "eth0" meta l4proto 6 th dport 22 accept`, `iifname "eth0" meta l4proto 6 th dport 8080 accept`,
		`iifname "docker0" meta l4proto 6 th dport 5201 drop`, `iifname "wg0" fib saddr . iif oif missing drop`,
		`iifname "eth0" oifname != "eth0" drop`} {
		if !strings.Contains(txt, want) {
			t.Errorf("model lacks %q", want)
		}
	}
	if strings.Contains(txt, "bad name") || strings.Contains(txt, "saddr 192") {
		t.Error("a bad name or an address class is in the model")
	}
}

type fakeBackend struct {
	applied [][]nft.Table
	removed int
	diff    string
}

func (f *fakeBackend) Apply(_ context.Context, ts []nft.Table) error {
	f.applied = append(f.applied, ts)
	return nil
}
func (f *fakeBackend) Verify(context.Context, nft.Table) (string, error) { return f.diff, nil }
func (f *fakeBackend) Remove(context.Context, []string) error            { f.removed++; return nil }

func conns(addrs ...string) func(context.Context, []uint16) ([]sockdiag.Conn, error) {
	return func(context.Context, []uint16) ([]sockdiag.Conn, error) {
		var out []sockdiag.Conn
		for _, a := range addrs {
			out = append(out, sockdiag.Conn{Local: netip.MustParseAddrPort(a)})
		}
		return out, nil
	}
}

// Never lock the owner out: no owner connection, nothing applied; with one, applied with its
// link; the link is kept for the next start; off removes NMB's tables.
func TestController(t *testing.T) {
	on := true
	b := &fakeBackend{}
	state := filepath.Join(t.TempDir(), "owner.json")
	c := &Controller{Backend: b, State: state, Enforce: func() (bool, string) { return on, "" }, Conns: conns()}
	c.Step(context.Background(), snap())
	if st := c.Status(); st.State != StateRefused || st.Reason != ReasonNoOwnerLink || len(b.applied) != 0 {
		t.Fatalf("no owner: %+v, applied %d", st, len(b.applied))
	}
	c.Conns = conns("192.0.2.10:22")
	c.Step(context.Background(), snap())
	if st := c.Status(); st.State != StateVerified || !slices.Equal(st.OwnerLinks, []string{"eth0"}) || len(b.applied) != 1 {
		t.Fatalf("owner: %+v", st)
	}
	c.Step(context.Background(), snap())
	if len(b.applied) != 1 {
		t.Error("an unchanged model was applied again")
	}
	again := &Controller{Backend: &fakeBackend{}, State: state, Enforce: c.Enforce, Conns: conns()}
	again.Step(context.Background(), snap())
	if st := again.Status(); st.State != StateVerified {
		t.Fatalf("restart without a session: %+v", st)
	}
	on = false
	c.Step(context.Background(), snap())
	if st := c.Status(); st.State != StateOff || b.removed != 1 {
		t.Fatalf("off: %+v removed %d", st, b.removed)
	}
}

// A verify that differs is unverified and applied again; an unreadable session list refuses.
func TestControllerFailures(t *testing.T) {
	b := &fakeBackend{diff: "chain input missing"}
	c := &Controller{Backend: b, Enforce: func() (bool, string) { return true, "" }, Conns: conns("192.0.2.10:8080")}
	c.Step(context.Background(), snap())
	c.Step(context.Background(), snap())
	if st := c.Status(); st.State != StateUnverified || st.Reason != ReasonVerify || len(b.applied) != 2 {
		t.Fatalf("verify: %+v applied %d", st, len(b.applied))
	}
	c2 := &Controller{Backend: &fakeBackend{}, Enforce: c.Enforce,
		Conns: func(context.Context, []uint16) ([]sockdiag.Conn, error) { return nil, errors.New("x") }}
	c2.Step(context.Background(), snap())
	if st := c2.Status(); st.State != StateRefused || st.Reason != ReasonOwnerRead {
		t.Fatalf("unreadable: %+v", st)
	}
}
