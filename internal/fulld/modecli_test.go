//go:build !router

package fulld

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netdsvc"
)

func modeNetd(t *testing.T, fn func(context.Context, netdsvc.ModeRequest) netdsvc.ModeReply) netdsvc.Dial {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "n.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	s := &netdsvc.Server{Listener: ln, PeerUIDs: []uint32{me}, Clock: nmbclock.New(nil, nil), Mode: fn,
		Status: func() netdsvc.Status { return netdsvc.Status{} }}
	go func() { _ = s.Serve(ctx) }()
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}
}

// --mode: root only, a fresh change id to netd, its answer printed; a refusal is its code.
func TestModeCommand(t *testing.T) {
	var got netdsvc.ModeRequest
	dial := modeNetd(t, func(_ context.Context, r netdsvc.ModeRequest) netdsvc.ModeReply {
		got = r
		if r.WAN == "bad" {
			return netdsvc.ModeReply{Code: "link_missing"}
		}
		return netdsvc.ModeReply{Applied: true, ConfirmBy: 99}
	})
	d := ModeDeps{UID: 0, Dial: dial, Clock: nmbclock.New(nil, nil), ID: func() (string, error) { return "abc", nil }}
	var out, errOut bytes.Buffer
	if code := Mode(d, ModeArgs{Mode: "router", LAN: "eth0", WAN: "eth1"}, &out, &errOut); code != 0 || got.ChangeID != "abc" || got.Op != netdsvc.OpModeSet {
		t.Fatalf("code %d out %q err %q got %+v", code, out.String(), errOut.String(), got)
	}
	if !strings.Contains(out.String(), `"change_id":"abc"`) || !strings.Contains(errOut.String(), "--mode-confirm abc") {
		t.Fatalf("out %q err %q", out.String(), errOut.String())
	}
	errOut.Reset()
	if code := Mode(d, ModeArgs{Mode: "router", LAN: "eth0", WAN: "bad"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "link_missing") {
		t.Fatalf("refusal: %d %q", code, errOut.String())
	}
	if code := Mode(d, ModeArgs{Confirm: "abc"}, &out, &errOut); code != 0 || got.Op != netdsvc.OpModeConfirm {
		t.Fatalf("confirm: %d %+v", code, got)
	}
	d.UID = 1000
	errOut.Reset()
	if code := Mode(d, ModeArgs{Confirm: "abc"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "root only") {
		t.Fatalf("non-root: %d %q", code, errOut.String())
	}
}
