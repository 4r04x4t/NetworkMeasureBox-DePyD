//go:build !router

package wgnl

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/nl"
)

const fam = 30

func dumpMsg(t *testing.T, build func(b *nl.Builder)) nl.Message {
	t.Helper()
	b := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmdGetDevice, 1))
	build(b)
	data, err := b.Done()
	if err != nil {
		t.Fatal(err)
	}
	return nl.Message{Header: nl.Header{Type: fam}, Data: data}
}

func ts(sec, nsec uint64) []byte {
	b := binary.NativeEndian.AppendUint64(nil, sec)
	return binary.NativeEndian.AppendUint64(b, nsec)
}

func allowed(a string, bits uint8) func(*nl.Builder) {
	return func(y *nl.Builder) {
		p := netip.MustParseAddr(a)
		f := uint16(unix.AF_INET)
		if p.Is6() {
			f = unix.AF_INET6
		}
		y.Uint16(aipFamily, f).Bytes(aipAddr, p.AsSlice()).Uint8(aipCIDR, bits)
	}
}

// peerAttrs is one peer of a dump with one allowed IP; more adds counters and the rest.
func peerAttrs(k wgkey.Key, ip func(*nl.Builder), more func(*nl.Builder)) func(*nl.Builder) {
	one := func(a *nl.Builder) { a.Nest(0, ip) }
	return func(p *nl.Builder) {
		p.Nest(0, func(x *nl.Builder) {
			x.Bytes(peerPublicKey, k[:])
			if more != nil {
				more(x)
			}
			x.Nest(peerAllowedIPs, one)
		})
	}
}

// F-DUMP's fixed cases: a peer split over two messages is merged; counters above 2^53 are
// exact; the 16-byte timespec; a PSK is reported only as present.
func TestDecodeDump(t *testing.T) {
	var k1, k2, psk wgkey.Key
	k1[0], k2[0], psk[0] = 1, 2, 9
	first := func(x *nl.Builder) {
		x.Bytes(peerPSK, psk[:]).Bytes(peerHandshake, ts(1700000000, 5e8)).Uint64(peerRxBytes, 1<<60).Uint64(peerTxBytes, 3).
			Bytes(peerEndpoint, sockaddr(netip.MustParseAddrPort("[2001:db8::5]:4500")))
	}
	m1 := dumpMsg(t, func(b *nl.Builder) {
		b.Uint32(devIfindex, 7).String(devIfname, "nmbwg0").Bytes(devPublicKey, k1[:]).Uint16(devListenPort, 51820)
		b.Nest(devPeers, peerAttrs(k2, allowed("192.0.2.2", 32), first))
	})
	m2 := dumpMsg(t, func(b *nl.Builder) {
		b.Uint32(devIfindex, 7).Nest(devPeers, peerAttrs(k2, allowed("2001:db8::2", 128), nil))
	})
	d, err := decodeDump([]nl.Message{m1, m2}, fam)
	if err != nil {
		t.Fatal(err)
	}
	if d.Index != 7 || d.PublicKey != k1 || d.ListenPort != 51820 || len(d.Peers) != 1 {
		t.Fatalf("%+v", d)
	}
	if p := d.Peers[0]; len(p.AllowedIPs) != 2 || !p.HasPSK || p.RxBytes != 1<<60 || p.Handshake != 1700000000500 || p.Endpoint.String() != "[2001:db8::5]:4500" {
		t.Fatalf("%+v", p)
	}
	if _, err := decodeDump([]nl.Message{{Header: nl.Header{Type: fam}, Data: []byte{0}}}, fam); err == nil {
		t.Fatal("short message read")
	}
}

// The 8- and 16-byte timespec by length; a wrong length or nanoseconds over a second refused.
func TestTimespec(t *testing.T) {
	if v, err := timespecMS(binary.NativeEndian.AppendUint32(binary.NativeEndian.AppendUint32(nil, 2), 3e6)); err != nil || v != 2003 {
		t.Fatal("8-byte timespec")
	}
	for _, bad := range [][]byte{make([]byte, 12), ts(1, 2e9)} {
		if _, err := timespecMS(bad); err == nil {
			t.Fatal("bad timespec read")
		}
	}
}

// The change message: REPLACE_PEERS, a removal carries only key and flag, keys as raw bytes.
func TestEncodeConfig(t *testing.T) {
	var priv, k wgkey.Key
	priv[0], k[0] = 4, 5
	port := uint16(51820)
	b, err := encodeConfig(binary.NativeEndian, 3, Config{PrivateKey: &priv, ListenPort: &port, ReplacePeers: true,
		Peers: []PeerConfig{{PublicKey: k, Remove: true, AllowedIPs: []netip.Prefix{netip.MustParsePrefix("192.0.2.2/32")}}}})
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := nl.ParseAttrs(binary.NativeEndian, b[nl.GenlHeaderLen:])
	if err != nil {
		t.Fatal(err)
	}
	f, _ := nl.Find(attrs, devFlags)
	if v, _ := f.Uint32(); v != devFReplace {
		t.Fatal("no REPLACE_PEERS")
	}
	peers, _ := nl.Find(attrs, devPeers)
	items, _ := peers.Attrs()
	fields, _ := items[0].Attrs()
	if len(fields) != 2 {
		t.Fatalf("a removal carries %d attributes", len(fields))
	}
	if _, err := encodeConfig(binary.NativeEndian, 3, Config{Peers: []PeerConfig{{}}}); err == nil {
		t.Fatal("peer without key encoded")
	}
}
