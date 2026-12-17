//go:build !router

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
		return askServer(t, ctx, &Server{PeerUIDs: peer, VPNUIDs: vpnPeer, Clock: clk, Log: lg}, line)
	}
	owner := []uint32{me}
	for _, c := range []struct {
		name          string
		peer, vpnPeer []uint32
		line          string
		ok            func(string) bool
	}{
		{"tail", owner, nil, `{"op":"log.tail","level":"info"}`, has("mode_set router")},
		{"level", owner, nil, `{"op":"log.level","level":"trace","minutes":5,"max_minutes":60,"by":"owner"}`, has(`"level":"trace"`)},
		{"unknown member", owner, nil, `{"op":"log.get","extra":1}`, has("bad_request")},
		{"over the bound", owner, nil, `{"op":"log.level","level":"debug","minutes":61,"max_minutes":60,"by":"owner"}`, has(`"refused":"invalid"`)},
		{"the VPN peer read the log", nil, owner, `{"op":"log.tail"}`, func(got string) bool { return !strings.Contains(got, "mode_set") }},
		{"a stranger", nil, nil, `{"op":"log.tail"}`, func(got string) bool { return got == "" }},
	} {
		if got := ask(c.peer, c.vpnPeer, c.line); !c.ok(got) {
			t.Fatalf("%s: %q", c.name, got)
		}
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
	if got := ask(owner, nil, `{"op":"log.purge"}`); !strings.Contains(got, `"purged"`) {
		t.Fatalf("purge: %q", got)
	}
}

func has(want string) func(string) bool {
	return func(got string) bool { return strings.Contains(got, want) }
}

// askServer serves s on a fresh socket, sends one request line and returns the whole reply.
func askServer(t *testing.T, ctx context.Context, s *Server, line string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s.Listener = ln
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
