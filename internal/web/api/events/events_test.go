//go:build !router

package events_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/export"
	"nmb/internal/web/api/events"
	"nmb/internal/web/server"
)

// checkBadQueries: every malformed filter is 400; from = to is one instant, from > to refused.
func checkBadQueries(t *testing.T, b *bed) {
	t.Helper()
	for _, q := range []string{"severity=warning", "severity=CRIT", "severity=error", "source=nope", "kind=outage%25",
		"kind=Outage_start", "kind=a", "limit=0", "limit=501", "limit=x", "from=yesterday", "to=2026-13-01",
		"from=2026-12-03T10:00:00", "unknown=1", "cursor=***"} {
		if a := b.get("/api/events?" + q); a.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", q, a.status, a.body)
		}
	}
	edge := strconv.FormatInt(baseTS, 10)
	if a := b.get("/api/events?from=" + strconv.FormatInt(baseTS+1, 10) + "&to=" + edge); a.status != http.StatusBadRequest || a.code(t) != server.CodeInvalid {
		t.Fatalf("from = to + 1: %d %s", a.status, a.body)
	}
	if l := b.get("/api/events?from=" + edge + "&to=" + edge).list(t); len(l.Events) != 1 || l.Events[0].TS != baseTS {
		t.Fatalf("from = to: %+v", l.Events)
	}
	if a := b.get("/api/events?from=2026-12-04&to=2026-12-03"); a.status != http.StatusBadRequest || a.code(t) != server.CodeInvalid {
		t.Fatalf("from > to: %d %s", a.status, a.body)
	}
}

// S02-R14, KF-0123, REQ-RM-0044: filters by F-04c codes only, from > to refused, kind exact,
// newest first, the cursor strict; limit within 1..500.
func TestS02c_EventsFilterAndPage(t *testing.T) {
	b := newBed(t)
	for i := range 10 {
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	b.out.openOne(baseTS + 3_600_000)
	checkBadQueries(t, b)

	all := b.get("/api/events").list(t)
	if len(all.Events) != 21 || all.NextCursor != nil {
		t.Fatalf("whole list: %d events, cursor %v", len(all.Events), all.NextCursor)
	}
	if i := notNewestFirst(all.Events); i > 0 {
		t.Fatalf("not newest first at %d: %d after %d", i, all.Events[i].ID, all.Events[i-1].ID)
	}
	crit := b.get("/api/events?severity=crit").list(t)
	if len(crit.Events) != 11 {
		t.Fatalf("crit: %d events, want 11 starts", len(crit.Events))
	}
	for _, e := range crit.Events {
		if e.Kind != "outage_start" || e.Severity != "crit" || e.Source != "probe" {
			t.Fatalf("crit filter let through %+v", e)
		}
	}
	checkFilterCounts(t, b)

	ids, pages := b.walk("limit=4")
	if len(ids) != 21 || pages != 6 {
		t.Fatalf("pages of 4: %d ids in %d pages", len(ids), pages)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] >= ids[i-1] {
			t.Fatalf("cursor not strict: %v", ids)
		}
	}
}

// checkFilterCounts: kind is a word, not a pattern; time_arg's three forms, ends included.
func checkFilterCounts(t *testing.T, b *bed) {
	t.Helper()
	from := strconv.FormatInt(baseTS+2*60_000, 10)
	to := strconv.FormatInt(baseTS+4*60_000, 10)
	for _, c := range []struct {
		name, query string
		want        int
	}{
		{"kind is a pattern", "kind=outage_en", 0},
		{"outage_end", "kind=outage_end&source=probe", 10},
		{"epoch ms range", "kind=outage_start&from=" + from + "&to=" + to, 3},
		{"day form", "from=2099-01-01", 0},
		{"RFC 3339 with offset", "to=2000-01-01T00:00:00%2B02:00", 0},
	} {
		if l := b.get("/api/events?" + c.query).list(t); len(l.Events) != c.want {
			t.Fatalf("%s: %d events, want %d", c.name, len(l.Events), c.want)
		}
	}
}

// S02-R14 (KF-0111): rows closed between pages neither repeat nor go missing below the cursor.
func TestS02c_PagingWhileOutagesClose(t *testing.T) {
	b := newBed(t)
	for i := range 6 {
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	first := b.get("/api/events?limit=5").list(t)
	b.out.close(baseTS+3_600_000, "all_targets_lost") // newer than every page: never in the walk below
	seen := map[int64]bool{}
	for _, e := range first.Events {
		seen[e.ID] = true
	}
	next := b.get("/api/events?limit=50&cursor=" + *first.NextCursor).list(t)
	for _, e := range next.Events {
		if seen[e.ID] {
			t.Fatalf("event %d twice", e.ID)
		}
		seen[e.ID] = true
	}
	if len(seen) != 12 || next.NextCursor != nil {
		t.Fatalf("%d events seen, cursor %v", len(seen), next.NextCursor)
	}
}

// S02-R15: a closed and an open outage give outage_start / outage_end with F-04c 3.4.5's
// params; the ids stay when the open outage closes.
func TestS02c_OutageEvents(t *testing.T) {
	b := newBed(t)
	id := b.out.close(baseTS, "gateway_lost")
	b.out.openOne(baseTS + 120_000)
	l := b.get("/api/events").list(t)
	if len(l.Events) != 3 {
		t.Fatalf("%d events: %+v", len(l.Events), l.Events)
	}
	open, end, start := l.Events[0], l.Events[1], l.Events[2]
	checkClosedOutage(t, start, end, id)
	if open.ID != 2*(id+1) || open.Kind != "outage_start" || open.Params["clock"] != "unsynced" || open.TS != baseTS+120_000 {
		t.Fatalf("open: %+v", open)
	}
	if strings.Contains(string(b.get("/api/events").body), `"detail"`) {
		t.Fatal("detail present without C-06's renderer")
	}
	b.out.closeOpen(baseTS + 180_000)
	l2 := b.get("/api/events").list(t)
	if len(l2.Events) != 4 || l2.Events[1].ID != open.ID || l2.Events[0].ID != open.ID+1 || l2.Events[2].ID != end.ID {
		t.Fatalf("ids moved after the close: %+v", l2.Events)
	}
}

// checkClosedOutage: the start and end events of a closed outage with their params.
func checkClosedOutage(t *testing.T, start, end events.Event, id int64) {
	t.Helper()
	if start.ID != 2*id || start.Kind != "outage_start" || start.Severity != "crit" || start.Source != "probe" ||
		start.TS != baseTS || num(start.Params["outage"]) != id || start.Params["cause"] != "gateway_lost" ||
		len(start.Params) != 2 {
		t.Fatalf("start: %+v", start)
	}
	checkOutageEnd(t, end, id)
}

// checkOutageEnd: the end event of a closed outage with its params.
func checkOutageEnd(t *testing.T, end events.Event, id int64) {
	t.Helper()
	if end.ID != 2*id+1 || end.Kind != "outage_end" || end.Severity != "info" || end.TS != baseTS+5000 ||
		num(end.Params["duration_ms"]) != 5000 || end.Params["duration_src"] != "mono" || num(end.Params["outage"]) != id ||
		len(end.Params) != 3 {
		t.Fatalf("end: %+v", end)
	}
}

// S02-R15 (verify m1): an outage timed on an unsynced clock marks its end too, and a clock
// step is not shown (clock_step waits for F-04c to declare it in spec/kinds.json).
func TestS02c_OutageEndClockMarks(t *testing.T) {
	b := newBed(t)
	id := b.out.closeMarked(baseTS)
	plain := b.out.close(baseTS+60_000, "all_targets_lost")
	l := b.get("/api/events?kind=outage_end").list(t)
	if len(l.Events) != 2 {
		t.Fatalf("%+v", l.Events)
	}
	marked, clean := l.Events[1], l.Events[0]
	if num(marked.Params["outage"]) != id || marked.Params["clock"] != "unsynced" || marked.Params["clock_step"] != nil {
		t.Fatalf("marked end: %+v", marked)
	}
	if num(clean.Params["outage"]) != plain || len(clean.Params) != 3 {
		t.Fatalf("plain end: %+v", clean)
	}
}

func num(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// B3: the cursor names its version; a v2 cursor on the file source and a v1 cursor on the C-02
// source are 400 pattern (the list starts again from the top), each source takes its own.
func TestS02c_CursorVersion(t *testing.T) {
	b := newBed(t)
	for i := range 3 {
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	v2 := cursorOf("v2." + strconv.FormatInt(baseTS, 10) + ".3")
	v1 := cursorOf("v1." + strconv.FormatInt(baseTS, 10) + ".3")
	if a := b.get("/api/events?cursor=" + v2); a.status != http.StatusBadRequest || a.code(t) != server.CodePattern {
		t.Fatalf("v2 on the file source: %d %s", a.status, a.body)
	}
	if l := b.get("/api/events?cursor=" + v1).list(t); len(l.Events) != 1 || l.Events[0].ID != 2 {
		t.Fatalf("v1 on the file source: %+v", l.Events)
	}

	var cookie string
	srv := newServer(t, b.clk, &cookie)
	c02 := &v2Source{}
	if err := events.Register(srv, events.Deps{Source: c02}); err != nil {
		t.Fatal(err)
	}
	if a := get(srv, b.clk, cookie, "/api/events?cursor="+v1); a.status != http.StatusBadRequest || a.code(t) != server.CodePattern {
		t.Fatalf("v1 on the C-02 source: %d %s", a.status, a.body)
	}
	if a := get(srv, b.clk, cookie, "/api/events?cursor="+v2); a.status != http.StatusOK || c02.got != (export.Key{TS: baseTS, ID: 3, Valid: true}) {
		t.Fatalf("v2 on the C-02 source: %d %s, key %+v", a.status, a.body, c02.got)
	}
	// forms that are not exactly what the box gives
	for _, text := range []string{"v1.0.0", "v1.-1.3", "v1.01.3", "v1.0.3.4", "v1.0", "v1.0.9007199254740992", "v3.0.3", "V1.0.3"} {
		if a := b.get("/api/events?cursor=" + cursorOf(text)); a.status != http.StatusBadRequest {
			t.Errorf("cursor %q: %d", text, a.status)
		}
	}
	if a := b.get("/api/events?cursor=" + cursorOf("v1.0.3") + "AA"); a.status != http.StatusBadRequest {
		t.Errorf("trailing bytes: %d", a.status)
	}
}

// Scan cap (brief 4.3): a filter matching nothing in limit x 4 events answers an empty page with
// next_cursor at the last scanned event, so the client moves on and reaches the end.
func TestS02c_ScanCapEmptyPageMoves(t *testing.T) {
	b := newBed(t)
	for i := range 30 { // 60 events, ids 61 down to 2
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	first := b.get("/api/events?limit=2&source=netd").list(t)
	if len(first.Events) != 0 || first.NextCursor == nil {
		t.Fatalf("first page: %+v", first)
	}
	// 8 scanned: 61 .. 54, so the cursor is at 54
	if want := cursorOf("v1." + strconv.FormatInt(baseTS+26*60_000, 10) + ".54"); *first.NextCursor != want {
		t.Fatalf("cursor %q, want %q", *first.NextCursor, want)
	}
	reads := b.out.reads
	ids, pages := b.walk("limit=2&source=netd")
	if len(ids) != 0 || pages != 8 { // ceil(60 / 8)
		t.Fatalf("%d ids in %d pages", len(ids), pages)
	}
	if b.out.reads-reads != pages {
		t.Fatalf("%d reads for %d pages", b.out.reads-reads, pages)
	}
	// matches after the cap are found by the next page
	b2 := newBed(t)
	for i := range 10 {
		b2.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	got, _ := b2.walk("limit=1&kind=outage_start")
	if len(got) != 10 {
		t.Fatalf("starts found: %v", got)
	}
}

// Before routerd hands its reader (no outage engine) the list is empty, not an error; a reader
// that breaks its contract is 503, never a page.
func TestS02c_NoReaderAndBrokenReader(t *testing.T) {
	var cookie string
	b := newBed(t)
	srv := newServer(t, b.clk, &cookie)
	src := events.NewFileSource()
	if err := events.Register(srv, events.Deps{Source: src}); err != nil {
		t.Fatal(err)
	}
	if a := get(srv, b.clk, cookie, "/api/events"); a.status != http.StatusOK || string(a.body) != `{"events":[]}` {
		t.Fatalf("no reader: %d %s", a.status, a.body)
	}
	src.Attach(func(after int64, limit int) events.OutagePage {
		return events.OutagePage{Rows: b.out.read(0, limit).Rows, More: true} // never moves
	})
	b.out.close(baseTS, "all_targets_lost")
	if a := get(srv, b.clk, cookie, "/api/events"); a.status != http.StatusServiceUnavailable {
		t.Fatalf("broken reader: %d %s", a.status, a.body)
	}
	// verify m2: ids that do not grow inside one page (no More) are caught by the id check
	src.Attach(func(after int64, limit int) events.OutagePage {
		rows := b.out.read(0, limit).Rows
		dup := rows[0]
		return events.OutagePage{Rows: append(rows, dup)}
	})
	if a := get(srv, b.clk, cookie, "/api/events"); a.status != http.StatusServiceUnavailable {
		t.Fatalf("ids not growing: %d %s", a.status, a.body)
	}
	if err := events.Register(srv, events.Deps{}); err == nil {
		t.Fatal("registered without a source")
	}
}

// S02-R21 (this area's row): events.list is GET /api/events, owner, rate r; events.own is not
// served on the general build; no session is 401.
func TestS02c_RouteRow(t *testing.T) {
	b := newBed(t)
	found := false
	for _, r := range b.srv.Routes() {
		if r.ID == events.RouteList {
			found = r.Method == http.MethodGet && r.Pattern == "/api/events" && r.Role == server.RoleOwner && r.Rate == server.RateRead
		}
		if r.ID == "events.own" {
			t.Fatal("events.own registered")
		}
	}
	if !found {
		t.Fatal("events.list row missing or not O/r")
	}
	if a := b.get("/api/events/own"); a.status != http.StatusNotFound {
		t.Fatalf("events.own: %d", a.status)
	}
	if a := get(b.srv, b.clk, "nope", "/api/events"); a.status != http.StatusUnauthorized {
		t.Fatalf("no session: %d", a.status)
	}
}

// The source contract seen from the outside: Next with a cancelled context fails.
func TestS02c_ContextCancelled(t *testing.T) {
	src := events.NewFileSource()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.Next(ctx, export.Key{}, 1, events.Filter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

// The file source follows the reader's More past its first page (64 rows): 70 closed outages
// give all 140 events.
func TestS02c_FileSourceFollowsMore(t *testing.T) {
	b := newBed(t)
	for i := range 70 {
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	ids, _ := b.walk("limit=500")
	if len(ids) != 140 || ids[0] != 141 || ids[len(ids)-1] != 2 {
		t.Fatalf("%d events, first %d", len(ids), ids[0])
	}
}

// notNewestFirst is the first index whose id is not below the one before, or 0.
func notNewestFirst(evs []events.Event) int {
	for i := 1; i < len(evs); i++ {
		if evs[i].ID >= evs[i-1].ID {
			return i
		}
	}
	return 0
}
