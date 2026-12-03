//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/wg/ctlproto"
)

// Only the allowed uids get an answer; a request is strict JSON; the one-time profile crosses
// the socket whole.
func TestControlSocket(t *testing.T) {
	s, _, _ := newSvc(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "ctl.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid()) // #nosec G115 -- a uid
	srv := &Server{Listener: ln, PeerUIDs: []uint32{me}, Svc: s, Clock: nmbclock.New(nil, nil)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	end := nmbclock.New(nil, nil).Wall().Add(5 * time.Second)
	rep, err := ctlproto.Call(ctx, path, ctlproto.Request{Verb: "peer.add", Name: "phone", Endpoint: "192.0.2.1"}, end)
	var is Issued
	if err != nil || !rep.OK || json.Unmarshal(rep.Issued, &is) != nil || is.Profile == "" || len(is.QRPNG) == 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, ok := ctlproto.Decode([]byte(`{"verb":"status","extra":1}`)); ok {
		t.Fatal("an unknown field was accepted")
	}
	if _, ok := ctlproto.Decode([]byte(`{"verb":"status"} {"verb":"status"}`)); ok {
		t.Fatal("two objects were accepted")
	}
	other := filepath.Join(dir, "other.sock")
	ln2, err := Listen(other)
	if err != nil {
		t.Fatal(err)
	}
	done2 := make(chan struct{})
	go func() {
		_ = (&Server{Listener: ln2, PeerUIDs: []uint32{me + 1}, Svc: s, Clock: nmbclock.New(nil, nil)}).Serve(ctx)
		close(done2)
	}()
	defer func() { cancel(); <-done2 }()
	if _, err := ctlproto.Call(ctx, other, ctlproto.Request{Verb: "status"}, end); err == nil {
		t.Fatal("a peer outside the list got an answer")
	}
}

// The bot's uid gets status, peer.add and peer.delete only: no start, stop or settings.
func TestControlSocketBot(t *testing.T) {
	s, _, _ := newSvc(t)
	path := filepath.Join(t.TempDir(), "ctl.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid()) // #nosec G115 -- a uid
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = (&Server{Listener: ln, BotUIDs: []uint32{me}, Svc: s, Clock: nmbclock.New(nil, nil)}).Serve(ctx)
		close(done)
	}()
	defer func() { cancel(); <-done }()
	end := nmbclock.New(nil, nil).Wall().Add(5 * time.Second)
	for _, r := range []ctlproto.Request{{Verb: "start"}, {Verb: "stop"}, {Verb: "settings.set", Settings: json.RawMessage(`{"port":1}`)}} {
		if rep, err := ctlproto.Call(ctx, path, r, end); err != nil || rep.OK || rep.Code != "invalid" {
			t.Errorf("%s: %+v %v", r.Verb, rep, err)
		}
	}
	if s.Store.Settings().Enabled {
		t.Fatal("the bot started the server")
	}
	for _, r := range []ctlproto.Request{{Verb: "status"}, {Verb: "peer.add", Name: "tab", Endpoint: "192.0.2.1"}, {Verb: "peer.delete", Name: "tab"}} {
		if rep, err := ctlproto.Call(ctx, path, r, end); err != nil || !rep.OK {
			t.Errorf("%s: %+v %v", r.Verb, rep, err)
		}
	}
}
