//go:build !router

package fulld

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

// tsStatus is a running node with a login link that must never reach --status.
const tsStatus = `{"BackendState":"Running","AuthURL":"https://login.tailscale.com/a/secret1",
 "TailscaleIPs":["100.101.102.103"],"Self":{"DNSName":"nmb.tail1.ts.net.","Online":true},
 "Peer":{"nodekey:a":{"ID":"nP1","Online":true},"nodekey:b":{"ID":"nP2","Online":false}}}`

// serveLocalAPI serves status and prefs on a Unix socket in a short folder; the path is returned.
func serveLocalAPI(t testing.TB, status string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ts")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/localapi/v0/status":
			_, _ = io.WriteString(w, status)
		case "/localapi/v0/prefs":
			_, _ = io.WriteString(w, `{"RouteAll":true,"AdvertiseRoutes":["10.0.0.0/8","0.0.0.0/0","::/0"]}`)
		default:
			http.NotFound(w, r)
		}
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = os.RemoveAll(dir) })
	return path
}

func TestStatusTailscaleLine(t *testing.T) {
	path := serveLocalAPI(t, tsStatus)
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)
	s := readTailscale(path, clk, false)
	got := s.line()
	want := "tailscale: running ipv4=100.101.102.103 name=nmb.tail1.ts.net online=true peers=1/2 advertise_exit_node=true routes=1 accept_routes=true\n"
	if got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}
	var buf bytes.Buffer
	w := &tailscaleOut{to: &buf, read: func() tsSummary { return s }, json: true}
	if _, err := w.Write([]byte("{\"state\":\"ok\"}\n")); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("%q: %v", buf.String(), err)
	}
	ts, _ := m["tailscale"].(map[string]any)
	if m["state"] != "ok" || ts["state"] != "running" || ts["peers"] != 2.0 {
		t.Fatalf("json %v", m)
	}
	if strings.Contains(buf.String()+got, "secret1") || strings.Contains(buf.String()+got, "login.tailscale") {
		t.Fatal("the login link reached --status")
	}
}

func TestStatusTailscaleNotRunning(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)
	s := readTailscale(filepath.Join(t.TempDir(), "none"), clk, false)
	if s.line() != "tailscale: not_running\n" {
		t.Fatalf("%q", s.line())
	}
	if got := string(WithMember([]byte("{}\n"), "tailscale", s, s.line(), true)); got != `{"tailscale":{"state":"not_running","online":null,"ipv4":null,"ipv6":null,"dns_name":null,"peers":null,"peers_online":null,"exit_node":null,"advertise_exit_node":null,"advertised_routes":null,"accept_routes":null}}`+"\n" {
		t.Fatalf("%s", got)
	}
}

// TestStatusDepsAddTailscale: with the socket set, nmbd --status of the full build prints the
// tailscale line after the daemon's answer and web_login.
func TestStatusDepsAddTailscale(t *testing.T) {
	p := tempPlaces(t)
	p.TailscaleSocket = serveLocalAPI(t, tsStatus)
	var out strings.Builder
	d := StatusDeps(p, false, &out, nil)
	if _, err := d.Out.Write([]byte("daemon: ok\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "daemon: ok\nweb_login: default\ntailscale: running ") {
		t.Fatalf("%q", out.String())
	}
	if len(p.laterAreas()) != 5 { // settings, report (R-03b), report mail (GAPS-5), automation (AUTO), Tailscale
		t.Fatal("the Tailscale area is not registered")
	}
}

// TestStatusTailscaleLoginLink (TS-INSTALL): while tailscaled waits for a login, root's --status
// has the link (a box with no display); without withLink (anyone else) it has not.
func TestStatusTailscaleLoginLink(t *testing.T) {
	path := serveLocalAPI(t, `{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/1a2b3c4d5e6f"}`)
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)
	if got := readTailscale(path, clk, true).line(); !strings.Contains(got, "needs_login") || !strings.HasSuffix(got, " login=https://login.tailscale.com/a/1a2b3c4d5e6f\n") {
		t.Fatalf("root line %q", got)
	}
	if got := readTailscale(path, clk, false).line(); strings.Contains(got, "login.tailscale") {
		t.Fatalf("line %q", got)
	}
}
