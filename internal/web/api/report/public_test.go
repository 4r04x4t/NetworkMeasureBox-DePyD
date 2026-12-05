//go:build !router

package report

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/donate"
	"nmb/internal/report/dossier"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

// publicBed is the report area on a real server: the switch and the LAN rule are the test's.
type publicBed struct {
	srv      *server.Server
	on, lan  atomic.Bool
	csvKinds []string
	clk      *fake.FakeClock
}

func newPublicBed(t *testing.T) *publicBed {
	b := &publicBed{clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
	path := filepath.Join(t.TempDir(), "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	h, err := login.NewHash([]byte("a long enough password"), 10000, random)
	if err != nil || login.WriteFile(path, h.Format(), own) != nil {
		t.Fatal(err)
	}
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: b.clk, Path: path, Owner: own, Random: random},
		OwnPath: filepath.Join(t.TempDir(), "own"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: l, Getuid: func() int { return 1000 },
		Health: func() string { return server.HealthOK }, PublicResults: b.on.Load,
		PublicPeer: func(netip.Addr, netip.AddrPort) bool { return b.lan.Load() }})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Deps{Clock: b.clk, Catalogue: cat,
		Load: func(_ context.Context, start, end int64) (*dossier.Data, error) {
			return &dossier.Data{Start: start, End: end, Generated: end, BoxID: "box-1"}, nil
		},
		CSV: func(_ context.Context, kind string, _, _ int64, out *bytes.Buffer) error {
			b.csvKinds = append(b.csvKinds, kind)
			out.WriteString("ts\n")
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *publicBed) get(target string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest("GET", target, nil)
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

// TestPublicResults (SMALLGAPS d): closed while off or for a peer that is not a LAN client; open
// for a LAN client while on: the page in the asked language, the 24 h report without the
// owner's files, the three public CSV files and no other.
func TestPublicResults(t *testing.T) {
	b := newPublicBed(t)
	for _, p := range []string{"/api/results", "/api/results/report", "/api/results/csv/speed"} {
		if w := b.get(p); w.Code != http.StatusUnauthorized {
			t.Fatalf("off: %s %d", p, w.Code)
		}
	}
	b.on.Store(true)
	if w := b.get("/api/results/csv/speed"); w.Code != http.StatusUnauthorized {
		t.Fatalf("on, not a LAN client: %d", w.Code)
	}
	b.lan.Store(true)
	w := b.get("/api/results?lang=de")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Messergebnisse") || !strings.Contains(w.Body.String(), `href="/api/results/report?lang=de"`) {
		t.Fatalf("page %d %s", w.Code, w.Body)
	}
	for _, a := range donate.Addresses() { // SUPPORT: the donation addresses at the page's foot, heading in German
		if !strings.Contains(w.Body.String(), "<code>"+a.Address+"</code>") || !strings.Contains(w.Body.String(), "Das Projekt unterstützen") {
			t.Fatalf("page without %s", a.Key)
		}
	}
	if w := b.get("/api/results/report?lang=hu"); w.Code != 200 || strings.Contains(w.Body.String(), "/api/report") ||
		strings.Contains(w.Body.String(), KindSpeedDetailed) {
		t.Fatalf("report %d", w.Code)
	}
	checkPublicCSV(t, b)
	if strings.Join(b.csvKinds, ",") != "ping,speed,outages" {
		t.Fatalf("kinds %v", b.csvKinds)
	}
}

// checkPublicCSV: the three public CSV files are served, no other, and the owner's route stays
// closed.
func checkPublicCSV(t *testing.T, b *publicBed) {
	t.Helper()
	for _, k := range publicKinds() {
		if w := b.get("/api/results/csv/" + k); w.Code != 200 {
			t.Fatalf("%s: %d", k, w.Code)
		}
	}
	for _, k := range []string{KindSpeedDetailed, KindEvents, "..%2fx"} {
		if w := b.get("/api/results/csv/" + k); w.Code == 200 {
			t.Fatalf("%s served", k)
		}
	}
	if w := b.get("/api/report/csv/speed"); w.Code != http.StatusUnauthorized {
		t.Fatalf("the owner's route opened: %d", w.Code)
	}
}
