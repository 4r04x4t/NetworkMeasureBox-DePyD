package dossier

import (
	"context"
	"strings"
	"testing"
)

// The speed log renders in every language with no script and no outside resource, one
// details section per test with its stored values and raw answer, escapes hostile texts, and
// keeps only the box's own links.
func TestRenderSpeedLog(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	d := fixture()
	d.Speed[0].RawJSON = str(`{"server":{"name":"<b>x</b>","id":7},"streams":[1,2],"tcp":{"rtt_us":900}}`)
	d.Speed = append(d.Speed, d.Speed[0])
	d.Speed[2].ID, d.Speed[2].TS, d.Speed[2].Engine = 3, t0+10_000_000, `ookla"><script>`
	d.CSV = CSVLinks{SpeedDetailed: "/api/report/csv/speed_detailed?window=24h", Speed: "javascript:alert(1)"}
	for _, l := range Langs {
		b, err := RenderSpeedLog(context.Background(), c, l, d)
		if err != nil {
			t.Fatal(l, err)
		}
		checkSpeedLogLang(t, l, string(b))
	}
	b, err := RenderSpeedLog(context.Background(), c, "en", d)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	// newest first; the error test is marked; the engine table has both engines
	for _, want := range []string{`<details class="failed">`, "94.00\u00a0Mbit/s", "This file is not signed."} {
		if !strings.Contains(s, want) {
			t.Errorf("en log has no %q", want)
		}
	}
	if strings.Index(s, "<details class=\"ok\"><summary>2026-11-30 03:40") > strings.Index(s, "timeout") {
		t.Error("the newest test is not first")
	}
	d.KeyFingerprint = "ab:cd"
	if b, _ := RenderSpeedLog(context.Background(), c, "en", d); strings.Contains(string(b), "not signed") {
		t.Error("a signed log says it is not signed")
	}
	if _, err := RenderSpeedLog(context.Background(), c, "xx", d); err == nil {
		t.Error("unknown language rendered")
	}
}

// checkSpeedLogLang: no hostile text or foreign link, three sections, the raw members and the
// box's own CSV link.
func checkSpeedLogLang(t *testing.T, l, s string) {
	t.Helper()
	for _, bad := range []string{"<script", "<img", "<b>", "javascript:", "https://", "speedlog."} {
		if strings.Contains(s, bad) {
			t.Errorf("%s: contains %q", l, bad)
		}
	}
	for _, want := range []string{"server.name", "tcp.rtt_us", "streams.1", `href="/api/report/csv/speed_detailed?window=24h"`} {
		if !strings.Contains(s, want) {
			t.Errorf("%s: no %q", l, want)
		}
	}
	if strings.Count(s, "<details") != 3 || strings.Count(s, "<svg") != 1 {
		t.Errorf("%s: sections wrong", l)
	}
}
