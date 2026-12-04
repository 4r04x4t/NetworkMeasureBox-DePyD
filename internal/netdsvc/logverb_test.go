package netdsvc

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nmbclock "nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
)

// The log verbs go to the owner's peers only (nmb-wg's uid gets its VPN verbs and nothing
// else); a tail holds the line written, and trace is allowed for netd; an unknown member is
// refused.
func TestServerLogVerbs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	lg, err := svclog.Open(obslog.CompNetd(), svclog.Options{Out: io.Discard, Trace: true})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	lg.Logf("mode_set router")
	clk := nmbclock.New(nil, nil)
	ask := func(peer, vpnPeer []uint32, line string) string {
		sock := filepath.Join(t.TempDir(), "s")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, PeerUIDs: peer, VPNUIDs: vpnPeer, Clock: clk, Log: lg}
		go func() { _ = s.Serve(ctx) }()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte(line + "\n"))
		b, _ := io.ReadAll(io.LimitReader(c, 1<<20))
		return string(b)
	}
	if got := ask([]uint32{me}, nil, `{"op":"log.tail","level":"info"}`); !strings.Contains(got, "mode_set router") {
		t.Fatalf("tail: %s", got)
	}
	if got := ask([]uint32{me}, nil, `{"op":"log.level","level":"trace","minutes":5,"max_minutes":60,"by":"owner"}`); !strings.Contains(got, `"level":"trace"`) {
		t.Fatalf("level: %s", got)
	}
	if got := ask([]uint32{me}, nil, `{"op":"log.get","extra":1}`); !strings.Contains(got, "bad_request") {
		t.Fatalf("unknown member: %s", got)
	}
	if got := ask([]uint32{me}, nil, `{"op":"log.level","level":"debug","minutes":61,"max_minutes":60,"by":"owner"}`); !strings.Contains(got, `"refused":"invalid"`) {
		t.Fatalf("over the bound: %s", got)
	}
	if got := ask(nil, []uint32{me}, `{"op":"log.tail"}`); strings.Contains(got, "mode_set") {
		t.Fatalf("the VPN peer read the log: %s", got)
	}
	if got := ask(nil, nil, `{"op":"log.tail"}`); got != "" {
		t.Fatalf("a stranger: %q", got)
	}
	rep, err := CallLog(ctx, func(ctx context.Context) (net.Conn, error) {
		sock := filepath.Join(t.TempDir(), "s")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			return nil, err
		}
		go func() { _ = (&Server{Listener: ln, PeerUIDs: []uint32{me}, Clock: clk, Log: lg}).Serve(ctx) }()
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}, clk, LogRequest{Op: svclog.VerbGet})
	if err != nil || rep.Log == nil || rep.Log.Component != "netd" || !rep.Log.Trace {
		t.Fatalf("CallLog: %+v %v", rep, err)
	}
}
