//go:build !router

package server_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/web/server"
)

type jobStore map[string]server.Job

func (s jobStore) Job(id string) (server.Job, bool) { j, ok := s[id]; return j, ok }

// F-04e 4.13: the id grammar <kind>-<1..2^53-1>; a known job, an unknown one, a broken store;
// a start answers 202 with Location.
func TestJobsIdGrammar(t *testing.T) {
	one := int64(1)
	fin := int64(1764666000000)
	store := jobStore{
		"speed-1":                    {ID: "speed-1", Kind: "speed", State: server.JobDone, StartedTS: &one, Route: "speed.run", FinishedTS: &fin, Result: json.RawMessage(`{"down":1}`)},
		"wifi_scan-9007199254740991": {ID: "wifi_scan-9007199254740991", Kind: "wifi_scan", State: server.JobRunning, StartedTS: &one, Route: "wifi.scan"},
		"ooni-7":                     {ID: "ooni-8", Kind: "ooni", State: server.JobDone, Route: "ooni.run"},      // the store gives another job
		"trace-2":                    {ID: "trace-2", Kind: "speed", State: server.JobDone, Route: "trace.run"},   // kind does not fit the id
		"speed-3":                    {ID: "speed-3", Kind: "speed", State: server.JobQueued, Route: "speed.run"}, // start not known
	}
	start := server.Route{ID: "test.start", Method: "POST", Pattern: "/api/test/start", Role: server.RoleOwner, Rate: server.RateAction,
		Handler: func(*server.Request) server.Answer { return server.JobStarted(store["wifi_scan-9007199254740991"]) }}
	bad := server.Route{ID: "test.badstart", Method: "POST", Pattern: "/api/test/badstart", Role: server.RoleOwner, Rate: server.RateAction,
		Handler: func(*server.Request) server.Answer { return server.JobStarted(store["speed-1"]) }} // a done job
	b := newBed(t, func(c *server.Config) { c.Jobs = store }, start, bad)
	ses := b.signIn()
	for id, status := range map[string]int{
		"speed-1": 200, "wifi_scan-9007199254740991": 200, "ooni-5": 404, "trace-2": 500, "ooni-7": 500,
		"speed-0": 400, "speed-01": 400, "speed-9007199254740992": 400, "speed-": 400, "-1": 400, "speed": 400,
		"nope-1": 400, "speed-1x": 400, "speed--1": 400, "speed-+1": 400, "SPEED-1": 400,
	} {
		a := b.get("/api/jobs/"+id, ses.headers()...)
		want(t, id, a, status, "")
		if status == 400 && a.errorOf(t).Issues[0].Code != server.CodePattern {
			t.Errorf("%s: %s", id, a.body)
		}
	}
	var got struct{ Job server.Job }
	if err := json.Unmarshal(b.get("/api/jobs/speed-1", ses.headers()...).body, &got); err != nil ||
		got.Job.State != "done" || got.Job.FinishedTS == nil || string(got.Job.Result) != `{"down":1}` {
		t.Fatalf("job %+v %v", got.Job, err)
	}
	// S-02b fix B1: a start time the store does not know is absent, never 0
	if body := b.get("/api/jobs/speed-3", ses.headers()...).body; strings.Contains(string(body), "started_ts") {
		t.Fatalf("unknown start shown: %s", body)
	}
	want(t, "without a session", b.get("/api/jobs/speed-1"), 401, server.CodeUnauthenticated)
	a := b.post("/api/test/start", "", ses.headers()...)
	want(t, "start", a, 202, "")
	if loc := a.header.Get("Location"); loc != "/api/jobs/wifi_scan-9007199254740991" {
		t.Fatalf("Location %q", loc)
	}
	want(t, "start answering a done job", b.post("/api/test/badstart", "", ses.headers()...), 500, server.CodeInternal)
	nostore := newBed(t, nil)
	want(t, "no job store", nostore.get("/api/jobs/speed-1", nostore.signIn().headers()...), 404, server.CodeNotFound)
}

func FuzzJobID(f *testing.F) {
	for _, s := range []string{"speed-1", "wifi_scan-9007199254740991", "speed-0", "a-1-1", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !server.ValidJobID(s) {
			return
		}
		i := strings.LastIndexByte(s, '-')
		kind, num := s[:i], s[i+1:]
		n, err := strconv.ParseUint(num, 10, 64)
		if !slices.Contains(server.JobKinds(), kind) || err != nil || n == 0 || n > 1<<53-1 || strconv.FormatUint(n, 10) != num {
			t.Fatalf("%q taken", s)
		}
	})
}
