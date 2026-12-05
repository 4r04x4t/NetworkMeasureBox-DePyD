//go:build !router

package oonisvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/ooni"
)

func TestParseRequest(t *testing.T) {
	for _, ok := range []string{`{"op":"status"}`, `{"op":"prepare"}`, `{"op":"remove"}`} {
		if _, err := ParseRequest([]byte(ok)); err != nil {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"", `{}`, `{"op":"run"}`, `{"op":"status","x":1}`, `{"op":"status"}{}`,
		`{"op":"../status"}`, `{"op":"status","pad":"` + strings.Repeat("a", requestMax) + `"}`} {
		if _, err := ParseRequest([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

type fakeSrc struct {
	body []byte
	hits int
	mu   sync.Mutex
}

func (f *fakeSrc) getter(t *testing.T) ooni.Getter {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		f.hits++
		f.mu.Unlock()
		_, _ = w.Write(f.body)
	}))
	t.Cleanup(srv.Close)
	return func(ctx context.Context, _ string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		return srv.Client().Do(req)
	}
}

func startServer(t *testing.T, p *Program, peer uint32) string {
	sock := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clk := clock.New(nil, nil)
	r := &Runner{Program: p, Reports: t.TempDir(), Home: t.TempDir(), Clock: clk, Logf: func(string) {},
		Start: func(context.Context, *os.File, []string) int { return 0 }}
	s := &Server{Listener: ln, PeerUID: peer, Program: p, Runner: r, Clock: clk, Logf: func(string) {}}
	go func() { _ = s.Serve(ctx) }()
	return sock
}

// program is a Program whose fetch ends are sent on done.
func program(t *testing.T, body []byte, src *fakeSrc) (*Program, chan string) {
	sum := sha256.Sum256(body)
	done := make(chan string, 4)
	return &Program{Dir: t.TempDir(), Asset: ooni.Asset{Name: "m", SHA256: hex.EncodeToString(sum[:])},
		Get: src.getter(t), Logf: func(c string) { done <- c }}, done
}

func ask(t *testing.T, sock, op string) Response {
	t.Helper()
	ctx, cancel := context.WithCancel(tier.RealDeadline(t, readBound))
	defer cancel()
	r, err := Ask(ctx, sock, op)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return r
}

func TestPrepareStatusRemove(t *testing.T) {
	body := []byte("pinned")
	src := &fakeSrc{body: body}
	p, done := program(t, body, src)
	sock := startServer(t, p, uint32(os.Getuid())) // #nosec G115 -- small test values; a Linux uid fits uint32
	if r := ask(t, sock, OpStatus); r.Program != ProgramAbsent || r.Version != ooni.PinnedVersion {
		t.Fatalf("%+v", r)
	}
	ask(t, sock, OpPrepare)
	if c := <-done; c != "ooni_svc_fetch_ok" {
		t.Fatal(c)
	}
	if r := ask(t, sock, OpStatus); r.Program != ProgramReady {
		t.Fatalf("%+v", r)
	}
	if r := ask(t, sock, OpRemove); r.Program != ProgramAbsent {
		t.Fatalf("%+v", r)
	}
}

func TestPrepareWrongProgram(t *testing.T) {
	src := &fakeSrc{body: []byte("not the pinned program")}
	p, done := program(t, []byte("pinned"), src)
	sock := startServer(t, p, uint32(os.Getuid())) // #nosec G115 -- small test values; a Linux uid fits uint32
	ask(t, sock, OpPrepare)
	if c := <-done; c != "ooni_svc_fetch_hash" {
		t.Fatal(c)
	}
	if r := ask(t, sock, OpStatus); r.Program != ProgramAbsent || r.Failure != "hash" {
		t.Fatalf("a wrong program was not refused: %+v", r)
	}
}

func TestStrangerRefused(t *testing.T) {
	src := &fakeSrc{body: []byte("pinned")}
	p, _ := program(t, []byte("pinned"), src)
	sock := startServer(t, p, uint32(os.Getuid())+1) // #nosec G115 -- small test values; a Linux uid fits uint32
	ctx, cancel := context.WithCancel(tier.RealDeadline(t, readBound))
	defer cancel()
	if _, err := Ask(ctx, sock, OpPrepare); err == nil {
		t.Fatal("a stranger got an answer")
	}
	if src.hits != 0 {
		t.Fatal("a stranger started a download")
	}
}

func TestBadRequestRefused(t *testing.T) {
	src := &fakeSrc{body: []byte("pinned")}
	p, _ := program(t, []byte("pinned"), src)
	sock := startServer(t, p, uint32(os.Getuid())) // #nosec G115 -- small test values; a Linux uid fits uint32
	if r := ask(t, sock, "run"); r.Refused != "bad_request" {
		t.Fatalf("%+v", r)
	}
}

func FuzzParseRequest(f *testing.F) {
	f.Add([]byte(`{"op":"status"}`))
	f.Add([]byte(`{"op":"run","groups":["websites"],"url":"https://example.com"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRequest(b)
		if err != nil {
			return
		}
		switch r.Op {
		case OpStatus, OpPrepare, OpRemove:
			if len(r.Groups) != 0 || r.URL != "" || r.Upload {
				t.Fatalf("a run's members on %q", r.Op)
			}
		case OpRun:
			if !ooni.ValidGroups(r.Groups) {
				t.Fatalf("groups %q", r.Groups)
			}
			if u, err := ooni.ValidTarget(r.URL); err != nil || u != r.URL {
				t.Fatalf("url %q", r.URL)
			}
		default:
			t.Fatalf("accepted %q", r.Op)
		}
	})
}
