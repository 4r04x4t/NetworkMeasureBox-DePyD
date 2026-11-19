package nl

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// errorMessage is a NLMSG_ERROR reply for seq with the code (0: an acknowledgement); the echoed
// request is a bare header of the given length field.
func errorMessage(order binary.ByteOrder, seq uint32, code int32, flags uint16, echoedLen uint32) []byte {
	body := make([]byte, 4)
	order.PutUint32(body, uint32(code)) // #nosec G115 -- the kernel's signed int, as its bits
	hdr := make([]byte, headerLen)
	order.PutUint32(hdr, echoedLen)
	body = append(body, hdr...)
	return Encode(order, Message{Type: msgError, Flags: flags, Seq: seq, Data: body})
}

// REQ-RM-1017, brief F-06 5.9: an error reply whose echoed request length is near 2 GiB is
// read without a panic on every CPU. On a 32-bit one (runs E and F, arm v7) the aligned length
// overflowed int and the slice start went negative.
func TestExtAckEchoedLengthNear2GiB(t *testing.T) {
	order := binary.LittleEndian
	for _, n := range []uint32{0x7ffffffc, 0x7ffffffd, 0x7ffffffe, 0x7fffffff, 0xfffffffc, 0xffffffff} {
		m := errorMessage(order, 1, -int32(unix.EPERM), flagAckTLVs, n)
		msgs, err := ParseMessages(order, m)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("echoed %#x: %v %v", n, msgs, err)
		}
		err = parseError(order, msgs[0].Flags, msgs[0].Data)
		var e *Errno
		if !errors.As(err, &e) || e.Errno != unix.EPERM || e.Text != "" {
			t.Errorf("echoed %#x: %v, want EPERM without a text", n, err)
		}
	}
}

// pairConn is a Conn on one end of a datagram socket pair; the test writes the "kernel's"
// replies into the other end before the request, and reads nothing the Conn sends.
func pairConn(t *testing.T) (*Conn, int) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = unix.Close(fds[0]), unix.Close(fds[1]) })
	return newConn(fds[0]), fds[1]
}

func reply(t *testing.T, fd int, msgs ...[]byte) {
	t.Helper()
	for _, m := range msgs {
		if _, err := unix.Write(fd, m); err != nil {
			t.Fatal(err)
		}
	}
}

// A failed nf_tables commit is acknowledged on the first message of the batch (Linux 6.18,
// nfnetlink_rcv_batch); SendBatch returns that error even though the rule's own acknowledgement
// and the sentinel's said nothing was wrong.
func TestBatchCommitErrorOnFirstMessage(t *testing.T) {
	c, kernel := pairConn(t)
	order := c.order
	// Sequences: begin 1, rule 2 (acknowledged), end 3, sentinel 4.
	reply(t, kernel,
		errorMessage(order, 1, -int32(unix.EPERM), 0, headerLen),
		errorMessage(order, 2, 0, 0, headerLen),
		errorMessage(order, 4, 0, 0, headerLen))
	msgs := []Message{{Type: unix.NFNL_MSG_BATCH_BEGIN}, {Type: nftType(unix.NFT_MSG_NEWRULE), Flags: FlagAck}, {Type: unix.NFNL_MSG_BATCH_END}}
	if err := c.SendBatch(msgs, Message{Type: nftType(unix.NFT_MSG_GETGEN)}); !errors.Is(err, unix.EPERM) {
		t.Fatalf("got %v, want the commit's EPERM", err)
	}
}

// A dump that ends with an error in its NLMSG_DONE, or whose messages say the dump changed while
// it was read (NLM_F_DUMP_INTR), is an error, not a complete list.
func TestDumpEndErrorAndInterrupted(t *testing.T) {
	c, kernel := pairConn(t)
	order := c.order
	link := Encode(order, Message{Type: unix.RTM_NEWLINK, Flags: FlagMulti, Seq: 1, Data: ifinfo(order, 1, 0, 0)})
	code := make([]byte, 4)
	order.PutUint32(code, uint32(0x100000000-int64(unix.ENOBUFS)))
	done := Encode(order, Message{Type: msgDone, Flags: FlagMulti, Seq: 1, Data: code})
	reply(t, kernel, link, done)
	if _, err := c.Links(); !errors.Is(err, syscall.ENOBUFS) {
		t.Fatalf("a dump that ended with ENOBUFS: %v", err)
	}
	intr := Encode(order, Message{Type: unix.RTM_NEWLINK, Flags: FlagMulti | flagDumpIntr, Seq: 2, Data: ifinfo(order, 1, 0, 0)})
	ok := Encode(order, Message{Type: msgDone, Flags: FlagMulti, Seq: 2, Data: make([]byte, 4)})
	reply(t, kernel, intr, ok)
	if _, err := c.Links(); !errors.Is(err, unix.EINTR) {
		t.Fatalf("an interrupted dump: %v", err)
	}
	clean := Encode(order, Message{Type: unix.RTM_NEWLINK, Flags: FlagMulti, Seq: 3, Data: ifinfo(order, 1, 0, 0)})
	reply(t, kernel, clean, Encode(order, Message{Type: msgDone, Flags: FlagMulti, Seq: 3, Data: make([]byte, 4)}))
	if l, err := c.Links(); err != nil || len(l) != 1 {
		t.Fatalf("a clean dump: %v %v", l, err)
	}
}

// 5.4.3: the VLAN, macvlan and VLAN-filtering bridge bodies carry their parent and data, read
// back by ParseLink as a dump answer gives them; bad ids, modes and parents are refused.
func TestKindBodies(t *testing.T) {
	order := binary.LittleEndian
	vlan, err := VlanBody(order, End{Name: "lan0.7"}, 4, 7)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := ParseLink(order, vlan); err != nil || l.Kind != "vlan" || l.Parent != 4 || l.Info.VlanID != 7 || l.Name != "lan0.7" {
		t.Errorf("vlan: %+v %v", l, err)
	}
}

// The macvlan and VLAN-filtering bridge bodies, read back the same way.
func TestMacvlanAndBridgeBodies(t *testing.T) {
	order := binary.LittleEndian
	mv, err := MacvlanBody(order, End{Name: "mv0"}, 5, MacvlanBridge)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := ParseLink(order, mv); err != nil || l.Kind != "macvlan" || l.Parent != 5 || l.Info.MacvlanMode != MacvlanBridge {
		t.Errorf("macvlan: %+v %v", l, err)
	}
	br, err := BridgeBody(order, End{Name: "br0"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := ParseLink(order, br); err != nil || l.Kind != "bridge" || !l.Info.VlanFiltering {
		t.Errorf("bridge: %+v %v", l, err)
	}
}

// Bad VLAN ids, macvlan modes and parent links, a negative route link and a move with neither a
// descriptor nor a process are refused before anything is sent.
func TestKindBodiesRefused(t *testing.T) {
	order := binary.LittleEndian
	for name, fn := range map[string]func() ([]byte, error){
		"vlan id 0":     func() ([]byte, error) { return VlanBody(order, End{Name: "x"}, 4, 0) },
		"vlan id 4095":  func() ([]byte, error) { return VlanBody(order, End{Name: "x"}, 4, 4095) },
		"no parent":     func() ([]byte, error) { return VlanBody(order, End{Name: "x"}, 0, 7) },
		"macvlan mode3": func() ([]byte, error) { return MacvlanBody(order, End{Name: "x"}, 4, 3) },
		// F-06b review round 2: the values written as uint32 are checked, not assumed.
		"route link -1": func() ([]byte, error) {
			return RouteBody(order, Route{Dst: netip.MustParsePrefix("192.0.2.0/24"), Link: -1})
		},
		"move to pid 0":  func() ([]byte, error) { return MoveBody(order, 2, -1, 0) },
		"move to pid -1": func() ([]byte, error) { return MoveBody(order, 2, -1, -1) },
	} {
		if _, err := fn(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
