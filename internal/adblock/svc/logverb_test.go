//go:build !router

package svc

import (
	"io"
	"strings"
	"testing"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
)

// The log verbs answer from the service's log; without one they are unsupported.
func TestLogVerbs(t *testing.T) {
	s := &Service{}
	if rep := s.Call(Request{Verb: "log.get"}); rep.OK || rep.Code != "unsupported" {
		t.Fatalf("%+v", rep)
	}
	lg, err := svclog.Open(obslog.CompAdblock(), svclog.Options{Out: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	s.LogSvc = lg
	lg.Logf("list_updated %d", 3)
	if rep := s.Call(Request{Verb: "log.tail", Level: "info", Q: "list_"}); !rep.OK || rep.Tail == nil || len(rep.Tail.Records) != 1 ||
		!strings.Contains(string(rep.Tail.Records[0]), "list_updated 3") {
		t.Fatalf("%+v", rep)
	}
	if rep := s.Call(Request{Verb: "log.level", Level: "trace", Minutes: 5, MaxMinutes: 60, By: "owner"}); rep.Code != "not_allowed" {
		t.Fatalf("trace for adblock: %+v", rep)
	}
	if rep := s.Call(Request{Verb: "log.level", Level: "debug", Minutes: 5, MaxMinutes: 60, By: "owner"}); !rep.OK || rep.Log.Level != "debug" {
		t.Fatalf("%+v", rep)
	}
}
