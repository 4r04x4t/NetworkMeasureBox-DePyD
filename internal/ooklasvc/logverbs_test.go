//go:build !router

package ooklasvc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	fake "nmb/internal/testbed/clock"
)

// TestLogVerbs (SMALLGAPS a): log.get, log.level and log.tail are answered from the service's
// log; the tail carries no secret; nothing is run.
func TestLogVerbs(t *testing.T) {
	lg, err := svclog.Open(obslog.CompSpeed(), svclog.Options{Clock: fake.New(time.Unix(1700000000, 0), nil), Out: &strings.Builder{}})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	lg.Logf("ookla_svc_request_refused key=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	b := newSvc(t, self(), nil, func(s *Server) { s.LogSvc = lg })
	call := LogCall(b.dial)
	st, _, err := call(context.Background(), Request{Op: svclog.VerbGet})
	var s svclog.State
	if err != nil || json.Unmarshal(st, &s) != nil || s.Component != "speed" || s.Level != "info" {
		t.Fatalf("get %s %v", st, err)
	}
	st, _, err = call(context.Background(), Request{Op: svclog.VerbLevel, Level: "debug", Minutes: 5, MaxMinutes: 60, By: "owner"})
	if err != nil || json.Unmarshal(st, &s) != nil || s.Level != "debug" {
		t.Fatalf("level %s %v", st, err)
	}
	if _, _, err := call(context.Background(), Request{Op: svclog.VerbLevel, Level: "trace", Minutes: 5, MaxMinutes: 60}); err == nil {
		t.Fatal("trace taken")
	}
	_, tail, err := call(context.Background(), Request{Op: svclog.VerbTail, Level: "info", Limit: 50})
	var pg obslog.Page
	if err != nil || json.Unmarshal(tail, &pg) != nil || !strings.Contains(string(tail), "ookla_svc_request_refused") {
		t.Fatalf("tail %s %v", tail, err)
	}
	if strings.Contains(string(tail), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=") {
		t.Fatalf("key in the tail: %s", tail)
	}
	if b.calls.Load() != 0 {
		t.Fatal("a log verb ran the program")
	}
}

func TestLogVerbsParse(t *testing.T) {
	for _, bad := range []string{`{"op":"log.get","iface":"eth0"}`, `{"op":"log.tail","server_id":3}`,
		`{"op":"log.tail","limit":501}`, `{"op":"run","level":"debug"}`, `{"op":"servers","q":"x"}`, `{"op":"log.nope"}`} {
		if _, err := ParseRequest([]byte(bad)); err == nil {
			t.Errorf("%s taken", bad)
		}
	}
}

// TestLogVerbsWithoutLog: a service without its structured log refuses, it does not crash.
func TestLogVerbsWithoutLog(t *testing.T) {
	b := newSvc(t, self(), nil)
	if _, _, err := LogCall(b.dial)(context.Background(), Request{Op: svclog.VerbTail}); err == nil {
		t.Fatal("answered without a log")
	}
}
