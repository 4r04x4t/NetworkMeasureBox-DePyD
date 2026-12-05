//go:build !router

package netdsvc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/firewall"
)

// G3C-10: the iPerf3 state is kept in netd's own file (0600, written only on a change, the
// loop nudged), read back by the firewall's hook; a damaged file is closed.
func TestIperf3File(t *testing.T) {
	file := filepath.Join(t.TempDir(), "iperf3.json")
	l := &Loop{Firewall: &firewall.Controller{}, Iperf3File: file}
	if iperf3Open(file) {
		t.Fatal("open without a file")
	}
	if r := l.Iperf3Set(context.Background(), Iperf3Request{Open: true}); !r.Applied || !r.Open || !iperf3Open(file) {
		t.Fatalf("%+v", r)
	}
	select {
	case <-l.nudges():
	default:
		t.Error("the loop was not nudged")
	}
	if r := l.Iperf3Set(context.Background(), Iperf3Request{Open: true}); !r.Applied {
		t.Fatalf("%+v", r)
	}
	select {
	case <-l.nudges():
		t.Error("an unchanged state stepped the firewall again")
	default:
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi, err)
	}
	for _, body := range []string{`{"format":"nmb-netd-iperf3/1","open":true,"x":1}`, `{"format":"other","open":true}`, `{"open":true}`, strings.Repeat(" ", 300) + `{}`} {
		_ = os.WriteFile(file, []byte(body), 0o600)
		if iperf3Open(file) {
			t.Errorf("open from %q", body)
		}
	}
	if r := (&Loop{}).Iperf3Set(context.Background(), Iperf3Request{Open: true}); r.Applied || r.Code != CodeUnsupported {
		t.Errorf("without a firewall: %+v", r)
	}
}

// G3C-11: nmb-iperf3's uid sends its one verb (through CallIperf3, over exchange) and nothing
// else; nmbd's uid may not send it.
func TestIperf3Gate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	var got []Iperf3Request
	set := func(_ context.Context, r Iperf3Request) Iperf3Reply {
		got = append(got, r)
		return Iperf3Reply{Applied: true, Open: r.Open, Enforce: true}
	}
	start := func(peer, iperfPeer []uint32, vpnPeer ...uint32) Dial {
		sock := filepath.Join(t.TempDir(), "netd.sock")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, PeerUIDs: peer, Iperf3UIDs: iperfPeer, VPNUIDs: vpnPeer, Iperf3: set,
			VPN: func(context.Context, VPNRequest) VPNReply { return VPNReply{Applied: true} }, Clock: nmbclock.New(nil, nil),
			Status: func() Status { return Status{Resolver: "no_input"} }}
		go func() { _ = s.Serve(ctx) }()
		return func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "unix", sock) }
	}
	clk := nmbclock.New(nil, nil)
	dial := start(nil, []uint32{me})
	if r, err := CallIperf3(ctx, dial, clk, true); err != nil || !r.Applied || !r.Open || !r.Enforce || len(got) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := Read(ctx, dial, clk); err == nil {
		t.Error("nmb-iperf3's uid read the status")
	}
	if out, err := callVPNLine(ctx, dial); err != nil || !strings.Contains(out, "bad_request") {
		t.Errorf("nmb-iperf3's uid sent a VPN verb: %q %v", out, err)
	}
	if _, err := CallIperf3(ctx, start(nil, nil, me), clk, true); err != ErrRefused || len(got) != 1 {
		t.Errorf("nmb-wg's uid sent the iPerf3 verb: %v", err)
	}
	if me != 0 {
		if _, err := CallIperf3(ctx, start([]uint32{me}, nil), clk, true); err != ErrRefused || len(got) != 1 {
			t.Errorf("nmbd's uid sent the verb: %v", err)
		}
	}
}

// callVPNLine sends a vpn.clear line and returns the raw answer.
func callVPNLine(ctx context.Context, dial Dial) (string, error) {
	c, err := dial(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	_, _ = c.Write([]byte(`{"op":"vpn.clear"}` + "\n"))
	b := make([]byte, 256)
	n, err := c.Read(b)
	return string(b[:n]), err
}
