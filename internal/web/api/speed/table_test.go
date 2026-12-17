//go:build !router

package speed_test

import (
	"strings"
	"testing"

	"nmb/internal/web/api/speed"
	"nmb/internal/web/server"
)

// S02-R21, T-CONF-3 (speed part): each registered row equals F-04e 4.17 with A3 and P6, copied
// here until spec/api/routes.json is generated (P5). speed.stop's alias /api/speedtest/cancel is
// its own row (S-01g has no alias rows).
func TestS02_RoutesMatchTable(t *testing.T) {
	want := map[string]server.RouteInfo{
		"speed.run":               {ID: "speed.run", Method: "POST", Pattern: "/api/speedtest", Role: "O", Rate: "a"},
		"speed.stop":              {ID: "speed.stop", Method: "POST", Pattern: "/api/speedtest/stop", Role: "O", Rate: "a"},
		"speed.stop.cancel":       {ID: "speed.stop.cancel", Method: "POST", Pattern: "/api/speedtest/cancel", Role: "O", Rate: "a"},
		"speed.experimental_stop": {ID: "speed.experimental_stop", Method: "POST", Pattern: "/api/speedtest/experimental/stop", Role: "O", Rate: "a"},
		"speed.results":           {ID: "speed.results", Method: "GET", Pattern: "/api/speed/results", Role: "O", Rate: "r"},
		"speed.antiban":           {ID: "speed.antiban", Method: "GET", Pattern: "/api/speed/anti-ban", Role: "O", Rate: "r"},
		"speed.antiban.clear": {ID: "speed.antiban.clear", Method: "POST", Pattern: "/api/speed/anti-ban/clear", Role: "O",
			Rate: "a"},
	}
	b := newBed(t)
	got := 0
	for _, r := range b.srv.Routes() {
		if !strings.HasPrefix(r.ID, "speed.") {
			continue
		}
		got++
		if w, ok := want[r.ID]; !ok || w != r {
			t.Fatalf("row %+v, want %+v", r, w)
		}
	}
	if got != len(want) {
		t.Fatalf("%d speed rows, want %d", got, len(want))
	}
	if a := b.do("GET", "/api/speedtest", ""); a.status != 405 {
		t.Fatalf("GET on a POST route: %d", a.status)
	}
}

// Every route needs the owner's session (role O).
func TestS02b_OwnerOnly(t *testing.T) {
	b := newBed(t)
	b.cookie = strings.Repeat("A", 43)
	for _, p := range []string{"/api/speed/results", "/api/jobs/speed-1"} {
		if a := b.do("GET", p, ""); a.status != 401 {
			t.Fatalf("%s: %d", p, a.status)
		}
	}
}

// S02-R20 (speed part): no answer of the area carries the session's cookie, the engine's raw
// output, the box id or error text.
func TestS02_NoSecretInAnyAnswer(t *testing.T) {
	b := newBed(t)
	blob, uid, text := `{"secret":"raw-engine"}`, "box-uid-77", "dial tcp: secret-host refused"
	r := statusRow(1, "error")
	r.RawJSON, r.BoxUID, r.Error = &blob, &uid, &text
	b.rows.add(r)
	cookie := b.cookie
	var bodies []answer
	bodies = append(bodies, b.do("POST", "/api/speedtest", `{"engine":"ookla"}`), b.do("POST", "/api/speedtest", `{}`),
		b.do("POST", "/api/speedtest", `{}`), b.do("GET", "/api/jobs/speed-1", ""), b.do("POST", "/api/speedtest/stop", `{}`),
		b.do("GET", "/api/speed/results", ""), b.do("GET", "/api/speed/results?cursor=%%%", ""))
	for _, a := range bodies {
		s := string(a.body)
		for _, bad := range []string{cookie, "raw-engine", "box-uid-77", "secret-host"} {
			if strings.Contains(s, bad) {
				t.Fatalf("%q in %s", bad, s)
			}
		}
	}
	_ = speed.RouteRun
}
