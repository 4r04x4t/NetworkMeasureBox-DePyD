//go:build !router && linux

package capture

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// TestNetnsCaptureSeesTrafficAndFilters: a real AF_PACKET capture on the box's link sees UDP
// sent to it, and the port filter keeps only the chosen port; the .pcap holds exactly the
// packets counted.
func TestNetnsCaptureSeesTrafficAndFilters(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, peer := b.Node("box"), b.Node("peer")
		b.Cable(box, "lan0", peer, "p0")
		boxIP, peerIP := reserved.IPv4(reserved.BlockISP, 1), reserved.IPv4(reserved.BlockISP, 2)
		b.Addr(box, "lan0", netip.PrefixFrom(boxIP, 24))
		b.Addr(peer, "p0", netip.PrefixFrom(peerIP, 24))
		f := Folder{Path: t.TempDir()}
		send := func() { _ = peer.Do(func() error { return sendUDP(boxIP) }) }
		st := captureOnce(t, box, f, 5001, send)
		if st.State != StDone || st.End != EndTime || st.Classes[ClassUDP].Packets != 3 || st.Packets != 3 {
			t.Fatalf("port 5001: %+v", st)
		}
		b2, err := f.ReadSmall(PcapName, MaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		ports, n := pcapPorts(t, b2)
		if n != 3 || ports[5002] != 0 || ports[5001] != 3 {
			t.Fatalf("pcap holds %d packets, ports %v", n, ports)
		}
		if st := captureOnce(t, box, f, 0, send); st.Classes[ClassUDP].Packets < 6 {
			t.Fatalf("no filter: %+v", st)
		}
	})
}

// captureOnce captures UDP on the box's lan0 for two seconds (port 0: any port) while send runs.
func captureOnce(t *testing.T, box *netns.Node, f Folder, port int, send func()) Status {
	t.Helper()
	var src Source
	if err := box.Do(func() (err error) { src, err = OpenPacket("lan0"); return err }); err != nil {
		t.Fatal(err)
	}
	h := Helper{F: f, Links: func() []string { return []string{"lan0"} }, Now: time.Now}
	d := h.deps()
	d.Open = func(string) (Source, error) { return src, nil }
	done := make(chan Status, 1)
	go func() {
		done <- Run(d, Want{ID: id1, Action: ActStart, Iface: "lan0", Secs: 2, Port: port, Proto: ProtoUDP})
	}()
	time.Sleep(200 * time.Millisecond)
	send()
	return <-done
}

// sendUDP sends three datagrams to each of the ports 5001 and 5002 of to, from a socket that is
// not connected (an ICMP unreachable of the box must not fail the next send).
func sendUDP(to netip.Addr) error {
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	for _, p := range []uint16{5001, 5002, 5001, 5002, 5001, 5002} {
		_, _ = c.WriteToUDPAddrPort([]byte("nmb"), netip.AddrPortFrom(to, p))
	}
	return nil
}

// pcapPorts reads the file's records (the format this package writes) and counts UDP
// destination ports of IPv4 packets.
func pcapPorts(t *testing.T, b []byte) (map[uint16]int, int) {
	t.Helper()
	le := binary.LittleEndian
	if len(b) < pcapHeadLen || le.Uint32(b) != pcapMagic {
		t.Fatal("no pcap header")
	}
	out, n := map[uint16]int{}, 0
	for b = b[pcapHeadLen:]; len(b) >= recordLen; n++ {
		incl := int(le.Uint32(b[8:]))
		rec := b[recordLen : recordLen+incl]
		ip := rec[sllLen:]
		if p := Parse(binary.BigEndian.Uint16(rec[14:]), ip); p.hasPorts {
			out[p.DPort]++
		}
		b = b[recordLen+incl:]
	}
	return out, n
}
