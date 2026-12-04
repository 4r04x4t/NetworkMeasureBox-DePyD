//go:build !router

package server

import (
	"net/http"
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
