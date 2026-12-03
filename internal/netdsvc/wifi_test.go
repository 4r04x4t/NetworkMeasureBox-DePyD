//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/platform/linux/nl80211"
)

type fakeWifi struct {
	ifs             []nl80211.Iface
	ifErr, linkErr  error
	scanErr         error
	closed, scanned int
}

func (f *fakeWifi) Interfaces(context.Context) ([]nl80211.Iface, error) { return f.ifs, f.ifErr }
func (f *fakeWifi) Link(context.Context, int32) (nl80211.Link, error) {
	return nl80211.Link{Connected: true, SignalDBm: -48, TxKbps: 390000}, f.linkErr
}
func (f *fakeWifi) Scan(context.Context, int32) ([]nl80211.BSS, error) {
	f.scanned++
	return []nl80211.BSS{{SSID: "a", SignalDBm: -80}, {SSID: "b", SignalDBm: -40}}, f.scanErr
}
func (f *fakeWifi) Close() error { f.closed++; return nil }

func withWifi(t *testing.T, f *fakeWifi, openErr error) {
	old := openWifi
	openWifi = func(context.Context) (wifiReader, error) {
		if openErr != nil {
			return nil, openErr
		}
		return f, nil
	}
	t.Cleanup(func() { openWifi = old })
}

func TestReadWifi(t *testing.T) {
	ctx := context.Background()
	withWifi(t, nil, errors.New("not_found"))
	if st := ReadWifi(ctx); st.State != WifiNone {
		t.Fatalf("no family: %+v", st)
	}
	f := &fakeWifi{ifs: []nl80211.Iface{{Index: 9, Name: "mon0", Type: "monitor"}, {Index: 3, Name: "wlan0", Type: "station"}}}
	withWifi(t, f, nil)
	st := ReadWifi(ctx)
	if st.State != WifiOK || len(st.Ifaces) != 2 || st.Ifaces[0].Name != "wlan0" || st.Ifaces[0].Link.SignalDBm != -48 {
		t.Fatalf("read %+v", st)
	}
	if st.Ifaces[1].Link.Connected || st.Ifaces[0].Scan[0].SSID != "b" || f.closed != 1 {
		t.Fatalf("monitor link, scan order or close: %+v closed=%d", st, f.closed)
	}
}

// A failed read is failed; a scan that fails leaves the list out; no interface is none.
func TestReadWifiFaults(t *testing.T) {
	ctx := context.Background()
	f := &fakeWifi{ifs: []nl80211.Iface{{Index: 3, Name: "wlan0", Type: "station"}}}
	withWifi(t, f, nil)
	f.linkErr = errors.New("x")
	if st := ReadWifi(ctx); st.State != WifiFailed {
		t.Fatalf("link error: %+v", st)
	}
	f.linkErr, f.scanErr = nil, errors.New("down")
	if st := ReadWifi(ctx); st.State != WifiOK || st.Ifaces[0].Scan != nil {
		t.Fatalf("scan error: %+v", st)
	}
	f.ifs = nil
	if st := ReadWifi(ctx); st.State != WifiNone {
		t.Fatalf("no interface: %+v", st)
	}
	f.ifErr = errors.New("x")
	if st := ReadWifi(ctx); st.State != WifiFailed {
		t.Fatalf("interface error: %+v", st)
	}
	f.ifErr = nil
	for i := range 6 {
		f.ifs = append(f.ifs, nl80211.Iface{Index: int32(i + 1), Type: "ap"})
	}
	if st := ReadWifi(ctx); len(st.Ifaces) != maxWifiIfaces {
		t.Fatalf("not bounded: %d", len(st.Ifaces))
	}
}

// The verb answers an allowed uid with the reader's state; without a reader it is refused.
func TestServerWifi(t *testing.T) {
	clk := nmbclock.New(nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	dialFor := func(fn func(context.Context) WifiStatus) Dial {
		sock := filepath.Join(t.TempDir(), "netd.sock")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, PeerUIDs: []uint32{me}, Clock: clk, Wifi: fn, Status: func() Status { return Status{} }}
		go func() { _ = s.Serve(ctx) }()
		return func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
	}
	want := WifiStatus{State: WifiOK, Ifaces: []WifiIface{{Iface: nl80211.Iface{Index: 3, Name: "wlan0", Type: "station"},
		Link: nl80211.Link{Connected: true, SignalDBm: -51}}}}
	st, err := CallWifi(ctx, dialFor(func(context.Context) WifiStatus { return want }), clk)
	if err != nil || st.State != WifiOK || st.Ifaces[0].Link.SignalDBm != -51 {
		t.Fatalf("call %+v %v", st, err)
	}
	if _, err := CallWifi(ctx, dialFor(nil), clk); !errors.Is(err, ErrRefused) {
		t.Fatalf("no reader: %v", err)
	}
}
