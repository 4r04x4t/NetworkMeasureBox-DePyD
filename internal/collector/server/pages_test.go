//go:build !router

package server

import (
	"net/http"
	"strings"
	"testing"
)

// TestPagesBesideBoxRoutes: every path that is not a box route or /health goes to the owner's
// pages; the box routes keep their exact match (a query or a doubled slash is not a box route).
func TestPagesBesideBoxRoutes(t *testing.T) {
	f := newFixture(t)
	var seen []string
	f.srv.o.Pages = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.RequestURI)
		w.WriteHeader(http.StatusTeapot)
	})
	if w := f.post(key1, body); w.Code != http.StatusOK {
		t.Fatalf("ingest with pages on: %d", w.Code)
	}
	for _, p := range []string{"/", "/box/" + uid, "/api/ingest?x=1"} {
		if w := f.do(http.MethodGet, p, "", "", nil, "198.51.100.7:40000"); w.Code != http.StatusTeapot {
			t.Errorf("%s: %d, want the pages", p, w.Code)
		}
	}
	if w := f.do(http.MethodGet, "/health", "", "", nil, "198.51.100.7:40000"); w.Code != http.StatusOK || len(seen) != 3 {
		t.Fatalf("/health: %d, pages saw %v", w.Code, seen)
	}
	if k := f.srv.PeerKey(newReq("198.51.100.7:1")); k == "" {
		t.Fatal("no address key for a public peer")
	}
}

func newReq(addr string) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = addr
	return r
}

// TestLowSpaceRefuses503: below 1 GiB or a tenth free, uploads get 503 storage full with
// Retry-After 900 and nothing is stored; with room again they are taken.
func TestLowSpaceRefuses503(t *testing.T) {
	f := newFixture(t)
	free := uint64(512 << 20)
	f.srv.space.read = func() (uint64, uint64, error) { return free, 100 << 30, nil }
	w := f.post(key1, body)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "900" ||
		!strings.Contains(w.Body.String(), "storage full") {
		t.Fatalf("low space: %d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	free = 50 << 30
	if w := f.post(key1, body); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("the figure was read again within 10 s: %d", w.Code)
	}
	f.clk.Advance(spaceEvery)
	if w := f.post(key1, body); w.Code != http.StatusOK {
		t.Fatalf("room again: %d", w.Code)
	}
}
