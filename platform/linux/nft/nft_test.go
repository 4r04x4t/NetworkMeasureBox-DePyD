package nft

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// sample has every match kind and statement of the model.
func sample() Table {
	mac := [6]byte{0x02, 0, 0, 0, 0, 1}
	return Table{Name: "nmb_test", Comment: "nmb:n-02", Chains: []Chain{
		{Name: "input", Type: TypeFilter, Hook: HookInput, Priority: PrioFilter - 5, Rules: []Rule{
			{Match: []Match{{Kind: Iif, Neg: true, Name: "lo"}, {Kind: FibDaddr, Neg: true, U32: RTNLocal},
				{Kind: FibDaddr, Neg: true, U32: RTNBroadcast}, {Kind: FibDaddr, Neg: true, U32: RTNMulticast}}, Stmt: Drop},
			{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: ICMPv6Type, U8: 134}}, Stmt: Accept},
			{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: FibSaddr}}, Stmt: Drop},
			{Match: []Match{{Kind: CtState, U32: StateEstablished | StateRelated}}, Stmt: Accept},
			{Match: []Match{{Kind: CtState, U32: StateInvalid}}, Stmt: Drop},
			{Match: []Match{{Kind: ICMPType, U8: 8}, {Kind: Limit, U32: 10}}, Stmt: Accept},
			{Match: []Match{{Kind: L4Proto, U8: 17}, {Kind: SPort, U16: 67}, {Kind: DPort, U16: 68}}, Stmt: Accept},
			{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: EtherSaddr, Neg: true, MAC: mac}}, Stmt: Accept},
			{Match: []Match{{Kind: L4Proto, U8: 6}, {Kind: DPort, U16: 22}}, Stmt: Drop},
		}},
		{Name: "forward", Type: TypeFilter, Hook: HookForward, Priority: PrioFilter, Rules: []Rule{
			{Match: []Match{{Kind: TCPSyn}}, Stmt: ClampMSS},
			{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: CtStatus, U32: StatusDNAT}}, Stmt: Accept},
			{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: Oif, Neg: true, Name: "v0"}}, Stmt: Drop},
		}},
		{Name: "postrouting", Type: TypeNAT, Hook: HookPostrouting, Priority: PrioSrcNAT, Rules: []Rule{
			{Match: []Match{{Kind: NfProto, U8: 2}, {Kind: Oif, Name: "v0"}}, Stmt: Masquerade},
		}},
		{Name: "prerouting", Type: TypeNAT, Hook: HookPrerouting, Priority: PrioDstNAT, Rules: []Rule{
			forwardRule(6, 8080, [4]byte{192, 0, 2, 1}, 80), forwardRule(17, 5353, [4]byte{192, 0, 2, 2}, 53),
		}},
	}}
}

// T-IFNAME-1: a bad link name is never encoded.
func TestNamesRefused(t *testing.T) {
	for _, n := range []string{"", "a b", `a"b`, "a/b", "0123456789abcdef", "ä", ".."} {
		tb := Table{Name: "nmb_x", Chains: []Chain{{Name: "input", Type: TypeFilter,
			Rules: []Rule{{Match: []Match{{Kind: Iif, Name: n}}, Stmt: Drop}}}}}
		if _, err := (enc{binary.LittleEndian}).tableMessages(tb); err == nil {
			t.Errorf("name %q encoded", n)
		}
	}
	if _, err := (enc{binary.LittleEndian}).tableMessages(Table{Name: "filter"}); err == nil {
		t.Error("a table without the nmb_ prefix was encoded")
	}
	port := Table{Name: "nmb_x", Chains: []Chain{{Name: "input", Type: TypeFilter,
		Rules: []Rule{{Match: []Match{{Kind: DPort, U16: 22}}, Stmt: Drop}}}}}
	if _, err := (enc{binary.LittleEndian}).tableMessages(port); err == nil {
		t.Error("a port without its protocol was encoded")
	}
}

// The encoding reads back through the normalizer; host-order fields differ between byte orders
// (5.7.3), network-order ones do not.
func TestEncodeOrders(t *testing.T) {
	r := Rule{Match: []Match{{Kind: CtState, U32: StateEstablished}, {Kind: L4Proto, U8: 6}, {Kind: DPort, U16: 22}}, Stmt: Accept}
	le, _ := enc{binary.LittleEndian}.ruleExprs(r)
	be, _ := enc{binary.BigEndian}.ruleExprs(r)
	a, err := Exprs(binary.LittleEndian, le)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Exprs(binary.BigEndian, be)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 8 || a[0] != b[0] || a[1] == b[1] || a[6] != b[6] {
		t.Fatalf("le %v\nbe %v", a, b)
	}
	if !strings.Contains(a[6], "=0016") {
		t.Errorf("port not in network order: %s", a[6])
	}
}

func TestText(t *testing.T) {
	txt := Text(sample())
	for _, want := range []string{"table inet nmb_test", "type filter hook input priority -5", `iifname != "lo"`,
		"fib saddr . iif oif missing drop", "meta nfproto ipv4 oifname \"v0\" masquerade", "tcp option maxseg size set rt mtu"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q:\n%s", want, txt)
		}
	}
}

func FuzzExprs(f *testing.F) {
	b, _ := enc{binary.LittleEndian}.ruleExprs(sample().Chains[0].Rules[0])
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = Exprs(binary.LittleEndian, b)
		_, _, _, _ = decodeRule(binary.LittleEndian, messageOf(b))
	})
}

// T-FWD-4 (part): only the two forwarding keys can be written here.
func TestForwardingKeys(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{FwdIPv4, FwdIPv6, "net/ipv4/tcp_sack"} {
		p := filepath.Join(dir, k)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := OpenForwarding(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Set(FwdIPv4, true); err != nil {
		t.Fatal(err)
	}
	if on, _ := f.Get(FwdIPv4); !on {
		t.Error("ipv4 forwarding not on")
	}
	if f.Set("net/ipv4/tcp_sack", true) == nil || f.Set("../x", true) == nil {
		t.Error("another key was written")
	}
}

// A DNAT is refused without ipv4 and tcp/udp, with port 0 or a non-unicast target; its text is
// nft's.
func TestDNATChecked(t *testing.T) {
	ok := Rule{Match: []Match{{Kind: NfProto, U8: 2}, {Kind: L4Proto, U8: 6}, {Kind: DPort, U16: 2222}},
		Stmt: DNAT, To: [4]byte{192, 0, 2, 10}, ToPort: 22}
	if err := validRule(ok); err != nil {
		t.Fatal(err)
	}
	if got := RuleText(ok); got != "meta nfproto ipv4 meta l4proto 6 th dport 2222 dnat ip to 192.0.2.10:22" {
		t.Error(got)
	}
	bad := []func(r *Rule){
		func(r *Rule) { r.Match = r.Match[1:] },
		func(r *Rule) { r.Match = r.Match[:1] },
		func(r *Rule) { r.ToPort = 0 },
		func(r *Rule) { r.To = [4]byte{} },
		func(r *Rule) { r.To = [4]byte{127, 0, 0, 1} },
		func(r *Rule) { r.To = [4]byte{224, 0, 0, 1} },
		func(r *Rule) { r.To = [4]byte{255, 255, 255, 255} },
	}
	for i, f := range bad {
		r := ok
		r.Match = slices.Clone(ok.Match)
		f(&r)
		if validRule(r) == nil {
			t.Errorf("case %d taken", i)
		}
	}
}

func forwardRule(l4 uint8, port uint16, to [4]byte, toPort uint16) Rule {
	return Rule{Match: []Match{{Kind: Iif, Name: "v0"}, {Kind: NfProto, U8: 2}, {Kind: L4Proto, U8: l4}, {Kind: DPort, U16: port}},
		Stmt: DNAT, To: to, ToPort: toPort}
}
