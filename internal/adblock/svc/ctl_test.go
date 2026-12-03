//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/adblock/ctlproto"
	nmbclock "nmb/internal/clock"
)

// T-N12-23 (this slice): only the allowed uids get an answer; a request is strict JSON.
func TestControlSocket(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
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
	rep, err := ctlproto.Call(ctx, path, ctlproto.Request{Verb: "status"}, end)
	var st Status
	if err != nil || !rep.OK || json.Unmarshal(rep.Status, &st) != nil || st.State != "on" {
		t.Fatalf("%+v %v", rep, err)
	}
	if rep, _ := ctlproto.Call(ctx, path, ctlproto.Request{Verb: "set_state", State: "off"}, end); !rep.OK || s.Status().State != "off" {
		t.Fatal("set_state")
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
