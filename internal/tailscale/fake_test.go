//go:build !router

package tailscale

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a LocalAPI over a Unix socket in a test folder: it answers status and prefs from
// its fields, records every PATCH body and POST, and refuses writes when readOnly.
type fakeAPI struct {
	mu       sync.Mutex
	status   string
	prefs    string
	readOnly bool
	patches  []map[string]any
	posts    []string
	bodies   map[string]string
	hosts    []string
	headers  []http.Header
	path     string
}

func newFake(t *testing.T, status, prefs string) *fakeAPI {
	t.Helper()
	dir, err := os.MkdirTemp("", "ts")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fakeAPI{status: status, prefs: prefs, path: filepath.Join(dir, "s")}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts = append(f.hosts, r.Host)
	f.headers = append(f.headers, r.Header.Clone())
	if r.Header.Get("Origin") != "" || r.Referer() != "" {
		http.Error(w, "invalid localapi request", http.StatusForbidden)
		return
	}
	write := r.Method != http.MethodGet
	if write && f.readOnly {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/localapi/v0/status":
		_, _ = io.WriteString(w, f.status)
	case "/localapi/v0/prefs":
		if r.Method == http.MethodPatch {
			var m map[string]any
			b, _ := io.ReadAll(r.Body)
			if json.Unmarshal(b, &m) != nil {
				http.Error(w, "bad", http.StatusBadRequest)
				return
			}
			f.patches = append(f.patches, m)
		}
		_, _ = io.WriteString(w, f.prefs)
	case "/localapi/v0/login-interactive", "/localapi/v0/logout", "/localapi/v0/start":
		f.posts = append(f.posts, r.URL.Path)
		if f.bodies == nil {
			f.bodies = map[string]string{}
		}
		b, _ := io.ReadAll(r.Body)
		f.bodies[r.URL.Path] = string(b)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAPI) lastPatch() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.patches) == 0 {
		return nil
	}
	return f.patches[len(f.patches)-1]
}

// statusRunning is an ipnstate.Status as tailscaled v1.104 writes it (shortened).
const statusRunning = `{
 "Version": "1.104.7-t1",
 "BackendState": "Running",
 "AuthURL": "",
 "TailscaleIPs": ["100.101.102.103", "fd7a:115c:a1e0::1"],
 "MagicDNSSuffix": "tail1234.ts.net",
 "CurrentTailnet": {"Name": "owner@example.com", "MagicDNSSuffix": "tail1234.ts.net", "MagicDNSEnabled": true},
 "Self": {"ID": "nSELF1CNTRL", "HostName": "nmb", "DNSName": "nmb.tail1234.ts.net.", "OS": "linux",
          "TailscaleIPs": ["100.101.102.103"], "Online": true, "KeyExpiry": "2027-05-01T00:00:00Z"},
 "Peer": {
  "nodekey:aa": {"ID": "nPHONE1CNTRL", "HostName": "phone", "DNSName": "phone.tail1234.ts.net.", "OS": "android",
                 "TailscaleIPs": ["100.64.0.2"], "Online": true},
  "nodekey:bb": {"ID": "nEXIT1CNTRL", "HostName": "exit<b>", "DNSName": "exit.tail1234.ts.net.", "OS": "linux",
                 "TailscaleIPs": ["100.64.0.3"], "Online": false, "LastSeen": "2026-12-01T10:00:00Z", "ExitNodeOption": true}
 }
}`

const prefsPlain = `{"WantRunning": true, "RouteAll": false, "ExitNodeID": "",
 "AdvertiseRoutes": ["192.168.8.0/24"], "RunSSH": false, "OperatorUser": "nmbd"}`
