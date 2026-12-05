//go:build !router

package nl80211

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"nmb/internal/testbed/tier"

	"nmb/internal/testbed/host"
	"nmb/platform/linux/nl"
)

func TestMain(m *testing.M) { host.Main(m) }

const fam = 28

func msg(t testing.TB, cmd uint8, build func(b *nl.Builder)) nl.Message {
	t.Helper()
	b := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmd, 1))
	build(b)
	data, err := b.Done()
	if err != nil {
		t.Fatal(err)
	}
	return nl.Message{Header: nl.Header{Type: fam}, Data: data}
}

func TestDecodeIfaces(t *testing.T) {
	msgs := []nl.Message{
		msg(t, 7, func(b *nl.Builder) {
			b.Uint32(attrIfindex, 3).String(attrIfname, "wlan0").Uint32(attrIftype, iftypeStation).Uint32(attrWiphyFrq, 5180)
		}),
		msg(t, 7, func(b *nl.Builder) { b.Uint32(attrIfindex, 4).String(attrIfname, "mon\x01").Uint32(attrIftype, 9) }),
		{Header: nl.Header{Type: 2}, Data: []byte{1}}, // another type is skipped
	}
	got, err := decodeIfaces(msgs, fam)
	if err != nil {
		t.Fatal(err)
	}
	want := []Iface{{Index: 3, Name: "wlan0", Type: "station", FreqMHz: 5180}, {Index: 4, Name: "", Type: "other"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v", got)
	}
	p2p := msg(t, 7, func(b *nl.Builder) { b.String(attrIfname, "x") })
	if got, err := decodeIfaces([]nl.Message{p2p}, fam); err != nil || len(got) != 0 {
		t.Fatalf("no index is skipped: %v %v", got, err)
	}
	bad := msg(t, 7, func(b *nl.Builder) { b.Uint32(attrIfindex, 0) })
	if _, err := decodeIfaces([]nl.Message{bad}, fam); !errors.Is(err, ErrMalformed) {
		t.Fatalf("index 0: %v", err)
	}
	if _, err := decodeIfaces([]nl.Message{{Header: nl.Header{Type: fam}, Data: []byte{1}}}, fam); !errors.Is(err, ErrMalformed) {
		t.Fatalf("short: %v", err)
	}
}

func TestDecodeStation(t *testing.T) {
	m := msg(t, cmdGetStation+2, func(b *nl.Builder) {
		b.Bytes(6, []byte{2, 0, 0, 0, 0, 1}) // the MAC is never decoded
		b.Nest(attrStaInfo, func(s *nl.Builder) {
			s.Uint8(staSignal, uint8(0xc4)) // -60
			s.Uint8(staSignalAvg, uint8(0xc2))
			s.Uint32(staConnected, 77)
			s.Nest(staTxBitrate, func(r *nl.Builder) { r.Uint32(rateBitrate32, 8667).Uint16(rateBitrate, 1) })
			s.Nest(staRxBitrate, func(r *nl.Builder) { r.Uint16(rateBitrate, 540) })
		})
	})
	l, err := decodeStation([]nl.Message{m}, fam)
	if err != nil {
		t.Fatal(err)
	}
	want := Link{Connected: true, SignalDBm: -60, SignalAvgDBm: -62, TxKbps: 866700, RxKbps: 54000, ConnectedS: 77}
	if l != want {
		t.Fatalf("got %+v", l)
	}
	if l, err := decodeStation(nil, fam); err != nil || l.Connected {
		t.Fatalf("empty dump: %+v %v", l, err)
	}
}

func TestDecodeScan(t *testing.T) {
	ies := []byte{0, 4, 'h', 'o', 'm', 'e', 1, 1, 0x82}
	m := msg(t, 34, func(b *nl.Builder) {
		b.Nest(attrBSS, func(s *nl.Builder) {
			s.Bytes(1, []byte{2, 0, 0, 0, 0, 2})
			s.Uint32(bssFrequency, 2412).Uint32(bssSignalMBM, mbm(-5500))
			s.Uint32(bssStatus, 1).Uint32(bssSeenMsAgo, 120).Bytes(bssIEs, ies)
		})
	})
	hidden := msg(t, 34, func(b *nl.Builder) {
		b.Nest(attrBSS, func(s *nl.Builder) {
			s.Uint32(bssFrequency, 5500).Uint32(bssSignalMBM, mbm(-8100)).Bytes(bssIEs, []byte{0, 2, 'a', 0x07})
		})
	})
	got, err := decodeScan([]nl.Message{m, hidden}, fam)
	if err != nil {
		t.Fatal(err)
	}
	want := []BSS{{SSID: "home", FreqMHz: 2412, SignalDBm: -55, Channel: 1, Security: SecOpen, Associated: true, SeenMsAgo: 120},
		{SSID: "", FreqMHz: 5500, SignalDBm: -81, Channel: 100, Security: SecOpen}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v", got)
	}
	many := make([]nl.Message, maxScans+5)
	for i := range many {
		many[i] = hidden
	}
	if got, _ := decodeScan(many, fam); len(got) != maxScans {
		t.Fatalf("not capped: %d", len(got))
	}
}

func mbm(v int32) uint32 { return uint32(v) } // #nosec G115 -- a test's s32

func TestSSIDOf(t *testing.T) {
	cases := []struct {
		ies  []byte
		want string
	}{
		{[]byte{0, 40}, ""},                     // longer than the rest
		{[]byte{3, 1, 9, 0, 2, 'o', 'k'}, "ok"}, // after another element
		{[]byte{0, 2, 0xc3, 0xa9}, "é"},         // UTF-8
		{nil, ""},
		{append([]byte{0, 33}, make([]byte, 33)...), ""}, // over 32 bytes
		{[]byte{0, 1, 0xff}, ""},                         // not UTF-8
	}
	for _, c := range cases {
		if got := ssidOf(c.ies); got != c.want {
			t.Errorf("%q: got %q", c.ies, got)
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte{5, 1, 0, 0, 8, 0, 3, 0, 1, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		m := []nl.Message{{Header: nl.Header{Type: fam}, Data: data}}
		_, _ = decodeIfaces(m, fam)
		_, _ = decodeStation(m, fam)
		_, _ = decodeScan(m, fam)
	})
}

// TestLiveReadOnly reads the real kernel's Wi-Fi state (NMB_WIFI_LIVE=1, e.g. on the Pi): it
// only reads, so it is safe beside a running wpa_supplicant.
func TestLiveReadOnly(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_WIFI_LIVE") // by hand: NMB_TESTBED_TIERS=harness NMB_WIFI_LIVE=1
	ctx := context.Background()
	b, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	ifs, err := b.Interfaces(ctx)
	if err != nil || len(ifs) == 0 {
		t.Fatalf("interfaces %v %v", ifs, err)
	}
	for _, x := range ifs {
		l, err := b.Link(ctx, x.Index)
		if err != nil {
			t.Fatal(err)
		}
		s, err := b.Scan(ctx, x.Index)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s %d MHz connected=%v signal=%d dBm tx=%d kbit/s rx=%d kbit/s; %d scan results",
			x.Name, x.Type, x.FreqMHz, l.Connected, l.SignalDBm, l.TxKbps, l.RxKbps, len(s))
	}
}
