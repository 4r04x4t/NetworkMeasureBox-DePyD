//go:build !router

package logsock

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestParseRequest(t *testing.T) {
	good := []string{`{"verb":"log.get"}`, `{"verb":"log.level","level":"debug","minutes":5,"max_minutes":60,"by":"owner"}`,
		`{"verb":"log.tail","level":"warn","q":"x","limit":500}`, `{"verb":"log.purge"}`}
	for _, g := range good {
		if _, err := ParseRequest([]byte(g)); err != nil {
			t.Errorf("%s refused", g)
		}
	}
	bad := []string{``, `{}`, `{"verb":"run"}`, `{"verb":"log.get","x":1}`, `{"verb":"log.get"}{}`,
		`{"verb":"log.tail","limit":501}`, `{"verb":"log.level","minutes":-1}`, `{"verb":"log.level","minutes":1441}`,
		`{"verb":"log.tail","q":"` + strings.Repeat("a", 65) + `"}`, `{"verb":"log.get","by":"` + strings.Repeat("a", 33) + `"}`,
		`{"verb":"log.get","pad":"` + strings.Repeat("a", 600) + `"}`}
	for _, b := range bad {
		if _, err := ParseRequest([]byte(b)); err == nil {
			t.Errorf("%s taken", b)
		}
	}
}

func FuzzParseRequest(f *testing.F) {
	f.Add([]byte(`{"verb":"log.tail","limit":3}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRequest(b)
		if err == nil && ((!svclog.IsVerb(r.Verb) && r.Verb != svclog.VerbPurge) || r.Limit > svclog.TailMax || len(b) > RequestMax) {
			t.Fatalf("taken %q", b)
		}
	})
}

// TestServeOwnerOnly: the own uid is answered; another peer uid gets no answer; secrets in a
// logged line are masked by svclog's scrubber before the tail reaches the peer.
func TestServeOwnerOnly(t *testing.T) {
	clk := fake.New(time.Unix(1700000000, 0), nil)
	lg, err := svclog.Open(obslog.CompBot(), svclog.Options{Clock: clk, Out: &strings.Builder{}})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	lg.Logf("sent to chat with token 123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawx")
	dir := t.TempDir()
	path := filepath.Join(dir, "log.sock")
	for _, tc := range []struct {
		uid    uint32
		answer bool
	}{{uint32(os.Getuid()), true}, {uint32(os.Getuid()) + 1, false}} { // #nosec G115 -- a uid
		ln, err := Listen(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o666 {
			t.Fatalf("mode %v", fi.Mode())
		}
		ctx, cancel := context.WithCancel(context.Background())
		s := &Server{Listener: ln, PeerUID: tc.uid, Log: lg, Now: time.Now}
		done := make(chan error, 1)
		go func() { done <- s.Serve(ctx) }()
		rep, err := Call(ctx, path, Request{Verb: svclog.VerbTail}, time.Now().Add(2*time.Second))
		cancel()
		<-done
		if !tc.answer {
			if err == nil {
				t.Fatalf("stranger answered: %+v", rep)
			}
			continue
		}
		if err != nil || !rep.OK {
			t.Fatalf("owner: %v %+v", err, rep)
		}
		var pg obslog.Page
		if json.Unmarshal(rep.Tail, &pg) != nil || len(pg.Records) == 0 {
			t.Fatalf("page %s", rep.Tail)
		}
		if strings.Contains(string(rep.Tail), "AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawx") {
			t.Fatalf("token in the tail: %s", rep.Tail)
		}
	}
	purged := Answer(lg, Request{Verb: svclog.VerbPurge})
	if !purged.OK || len(purged.Purged) == 0 {
		t.Fatalf("purge answer: %+v", purged)
	}
}
