//go:build !router

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	tbclock "nmb/internal/testbed/clock"
)

const (
	key1 = "nmbc_testkeytestkeytestkeytestkey1"
	key2 = "nmbc_testkeytestkeytestkeytestkey2"
	uid  = "nmb-abcd-efgh-jkmn"
	body = `{"protocol": 1, "box_uid": "` + uid + `", "speedtests": [{"id": 1, "ts": 1799999000000, "engine": "rtr", "down_bps": 90000000}]}`
)

type fixture struct {
	dir   string
	clk   *tbclock.FakeClock
	hold  *settings.Holder
	store *store.Store
	srv   *Server
}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	f := &fixture{dir: t.TempDir(), clk: tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)}
	for i, k := range []string{key1, key2} {
		name := "box" + strconv.Itoa(i+1)
		if err := settings.Update(f.dir, func(s *settings.Snapshot) (*settings.Snapshot, error) {
			return s.WithToken(name, settings.Digest(k), 1, 1)
		}); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if f.hold, err = settings.NewHolder(f.dir, f.clk, nil); err != nil {
		t.Fatal(err)
	}
	if f.store, err = store.Open(f.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.store.Close() })
	f.srv = New(Options{Clock: f.clk, Settings: f.hold, Store: f.store, Log: testLog(t)})
	return f
}

func testLog(t testing.TB) *obslog.Logger {
	t.Helper()
	lg, err := svclog.Open(obslog.CompCollectorSrv(), svclog.Options{Out: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lg.Close)
	return lg.Logger()
}

// do sends one request through the handler as a peer from addr.
func (f *fixture) do(method, target, token, payload string, hdr map[string]string, addr string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(payload))
	r.RemoteAddr = addr
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	return w
}

func (f *fixture) post(token, payload string) *httptest.ResponseRecorder {
	return f.do(http.MethodPost, "/api/ingest", token, payload, nil, "198.51.100.7:40000")
}

func writeFile(path, data string) error { return os.WriteFile(path, []byte(data), 0o600) }
