package nl

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// addrMessage is RTM_NEWADDR for 192.0.2.1/24 on link 2, sequence 1.
func addrMessage(t *testing.T, order binary.ByteOrder) []byte {
	t.Helper()
	p := netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 1), 24)
	body, err := AddrBody(order, 2, p)
	if err != nil {
		t.Fatal(err)
	}
	return Encode(order, Message{Type: unix.RTM_NEWADDR, Flags: FlagRequest | FlagAck | FlagCreate | FlagExcl, Seq: 1, Data: body})
}

// REQ-RM-1017: the encoder writes the host's byte order through an explicit binary.ByteOrder,
// and addresses in network order; golden bytes made by hand from linux/netlink.h and
// linux/if_addr.h for a little-endian and a big-endian host.
func TestNlEncodeNativeOrder(t *testing.T) {
	cases := []struct {
		name  string
		order binary.ByteOrder
		want  string
	}{
		{"little-endian", binary.LittleEndian, `28000000 1400 0506 01000000 00000000
			02180000 02000000  08000200 c0000201  08000100 c0000201`},
		{"big-endian", binary.BigEndian, `00000028 0014 0605 00000001 00000000
			02180000 00000002  00080002 c0000201  00080001 c0000201`},
	}
	for _, c := range cases {
		if got, want := addrMessage(t, c.order), unhex(t, c.want); !bytes.Equal(got, want) {
			t.Errorf("%s:\n got %x\nwant %x", c.name, got, want)
		}
	}
	bridge := map[binary.ByteOrder]string{
		binary.LittleEndian: `00000000 00000000 00000000 00000000  08000300 62723000  10001280 0b000100 62726964 67650000`,
		binary.BigEndian:    `00000000 00000000 00000000 00000000  00080003 62723000  00108012 000b0001 62726964 67650000`,
	}
	for order, want := range bridge {
		got, err := KindBody(order, End{Name: "br0"}, "bridge")
		if err != nil || !bytes.Equal(got, unhex(t, want)) {
			t.Errorf("%v: bridge body %x, %v", order, got, err)
		}
	}
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
		if !bytes.Equal(addrMessage(t, binary.NativeEndian), unhex(t, cases[0].want)) {
			t.Error("this little-endian host does not use the little-endian golden form")
		}
	}
}

// The parser reads back what the encoder wrote, in both byte orders, and refuses lengths that
// leave the data.
func TestParseRoundTripAndRefusals(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		msgs, err := ParseMessages(order, append(addrMessage(t, order), addrMessage(t, order)...))
		if err != nil || len(msgs) != 2 || msgs[1].Seq != 1 || msgs[0].Type != unix.RTM_NEWADDR {
			t.Fatalf("%v: %+v %v", order, msgs, err)
		}
		attrs, err := ParseAttrs(order, msgs[0].Data[8:])
		if err != nil || len(attrs) != 2 {
			t.Fatalf("%v: attrs %v %v", order, attrs, err)
		}
		if a, ok := Find(attrs, unix.IFA_LOCAL); !ok || !bytes.Equal(a.Value, []byte{192, 0, 2, 1}) {
			t.Fatalf("%v: IFA_LOCAL %v", order, a)
		}
	}
	bad := [][]byte{
		{1, 2, 3}, // shorter than a header
		unhex(t, "ff000000 0000 0000 00000000 00000000"), // length past the end
		unhex(t, "08000000 0000 0000 00000000 00000000"), // length below the header
	}
	for _, b := range bad {
		if _, err := ParseMessages(binary.LittleEndian, b); !errors.Is(err, errMalformed) {
			t.Errorf("%x accepted: %v", b, err)
		}
	}
	if _, err := ParseAttrs(binary.LittleEndian, unhex(t, "09000100 01020304")); !errors.Is(err, errMalformed) {
		t.Errorf("an attribute past the end was accepted: %v", err)
	}
}

// An error message with an errno and the kernel's extended text comes back as *Errno.
func TestErrorWithExtendedAck(t *testing.T) {
	order := binary.LittleEndian
	req := Encode(order, Message{Type: unix.RTM_NEWLINK, Seq: 7})
	b := NewBuilder(order).Raw(binary.LittleEndian.AppendUint32(nil, uint32(0x100000000-int64(unix.EEXIST))))
	b.Raw(req).String(extAckMsg, "File exists")
	body, _ := b.Done()
	err := parseError(order, flagAckTLVs, body)
	var e *Errno
	if !errors.As(err, &e) || !errors.Is(err, syscall.EEXIST) || e.Text != "File exists" {
		t.Fatalf("got %v", err)
	}
	if err := parseError(order, 0, make([]byte, 20)); err != nil {
		t.Fatalf("an acknowledgement is an error: %v", err)
	}
}

// The netem body puts the delay in TCA_NETEM_LATENCY64 as nanoseconds and refuses bad values.
func TestNetemBody(t *testing.T) {
	order := binary.LittleEndian
	body, err := NetemBody(order, 3, Netem{Delay: 150_000_000, LossPct: 100})
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := ParseAttrs(order, body[20:])
	if err != nil {
		t.Fatal(err)
	}
	opts, ok := Find(attrs, unix.TCA_OPTIONS)
	if !ok || len(opts.Value) < netemQoptLen {
		t.Fatalf("options %v", opts)
	}
	if order.Uint32(opts.Value[8:]) != 0xffffffff || order.Uint32(opts.Value[4:]) != defaultLimit {
		t.Fatalf("qopt %x", opts.Value[:netemQoptLen])
	}
	inner, err := ParseAttrs(order, opts.Value[netemQoptLen:])
	if err != nil {
		t.Fatal(err)
	}
	if lat, ok := Find(inner, netemLatency64); !ok || order.Uint64(lat.Value) != 150_000_000 {
		t.Fatalf("latency %v", lat)
	}
	for _, n := range []Netem{{Delay: -1}, {LossPct: 101}, {DuplicatePct: -0.5}} {
		if _, err := NetemBody(order, 3, n); err == nil {
			t.Errorf("%+v accepted", n)
		}
	}
}

// The nf_tables transaction is a batch: begin, table, chain, rules, end; values in network order.
func TestNftBatchShape(t *testing.T) {
	tab := NftTable{Family: unix.NFPROTO_INET, Name: "t", Chains: []NftChain{{
		Name: "input", Hook: unix.NF_INET_LOCAL_IN, Policy: VerdictDrop,
		Rules: []NftRule{{IifName: "lan0", L4Proto: unix.IPPROTO_TCP, DPort: 22, Verdict: VerdictAccept}},
	}}}
	msgs, err := NftMessages(binary.LittleEndian, tab)
	if err != nil {
		t.Fatal(err)
	}
	batch := Batch(msgs)
	types := []uint16{unix.NFNL_MSG_BATCH_BEGIN, nftType(unix.NFT_MSG_NEWTABLE), nftType(unix.NFT_MSG_NEWCHAIN),
		nftType(unix.NFT_MSG_NEWRULE), unix.NFNL_MSG_BATCH_END}
	if len(batch) != len(types) {
		t.Fatalf("%d messages", len(batch))
	}
	for i, m := range batch {
		if m.Type != types[i] {
			t.Errorf("message %d type %#x, want %#x", i, m.Type, types[i])
		}
	}
	if !bytes.Contains(batch[3].Data, []byte{0, 22}) || !bytes.Equal(batch[0].Data, []byte{0, 0, 0, 10}) {
		t.Errorf("port or resource id not in network order: %x / %x", batch[3].Data, batch[0].Data)
	}
	bad := tab
	bad.Chains = []NftChain{{Name: "c", Rules: []NftRule{{DPort: 53}}}}
	if _, err := NftMessages(binary.LittleEndian, bad); err == nil {
		t.Error("a port without TCP or UDP was accepted")
	}
}
