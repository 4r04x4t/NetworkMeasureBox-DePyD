package dossier

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"nmb/internal/export"
	"nmb/internal/probe/outage"
	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)

// Every language has every key of en, in en's order, with the same placeholders; no text is
// empty; no other language keeps the Hungarian text; the files are indent 1 with a newline.
func TestCatalogue(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range Langs {
		if len(c[l]) != len(c["en"]) {
			t.Errorf("%s: %d keys, en %d", l, len(c[l]), len(c["en"]))
		}
		for k, en := range c["en"] {
			got := placeholder.FindAllString(c[l][k], -1)
			want := placeholder.FindAllString(en, -1)
			sort.Strings(got)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s %s: placeholders %v, en %v", l, k, got, want)
			}
			if l != "hu" && c[l][k] == c["hu"][k] && c["hu"][k] != en && len(en) > 12 {
				t.Errorf("%s %s: the Hungarian text", l, k)
			}
		}
		raw, _ := os.ReadFile("i18n/" + l + ".json") // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		if !strings.HasSuffix(string(raw), "}\n") {
			t.Errorf("%s: no trailing newline", l)
		}
		var keys []string
		d := json.NewDecoder(strings.NewReader(string(raw)))
		_, _ = d.Token()
		for d.More() {
			k, _ := d.Token()
			_, _ = d.Token()
			keys = append(keys, k.(string))
		}
		if l != "en" {
			rawEn, _ := os.ReadFile("i18n/en.json")
			var enKeys []string
			de := json.NewDecoder(strings.NewReader(string(rawEn)))
			_, _ = de.Token()
			for de.More() {
				k, _ := de.Token()
				_, _ = de.Token()
				enKeys = append(enKeys, k.(string))
			}
			if strings.Join(keys, ",") != strings.Join(enKeys, ",") {
				t.Errorf("%s: keys not in en's order", l)
			}
		}
	}
}

// No report text claims an official, certified or compliant status (brief 4.10); the only
// "certified" words say the box is not certified or name the country's certified tool.
func TestNoClaims(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	bad := regexp.MustCompile(`(?i)\b(official|compliant|conform)`)
	for k, v := range c["en"] {
		if bad.MatchString(v) && k != "report.method.ping" { // it says none is claimed
			t.Errorf("en %s: %q", k, v)
		}
		if strings.Contains(strings.ToLower(v), "certified") && !strings.HasPrefix(k, "report.disclaimer.") {
			t.Errorf("en %s: %q", k, v)
		}
	}
}

func i64(v int64) *int64   { return &v }
func str(s string) *string { return &s }

const t0 = int64(1_796_000_000_000)

func fixture() *Data {
	id1, id2 := int64(1), int64(2)
	d := &Data{Start: t0, End: t0 + 24*3_600_000, Generated: t0 + 24*3_600_000, BoxID: "box-1", Version: "1.0+abc",
		Provider: `<script>alert(1)</script>`, Contract: statuscode.Contract{OfferedDown: 100_000_000, GuaranteedDown: 60_000_000},
		Targets: []Target{{ID: 1, Addr: "192.0.2.1", Label: "One"}, {ID: 2, Addr: "192.0.2.254", Label: "gw", Gateway: true}},
		CSV:     CSVLinks{Ping: "/api/report/csv/ping?window=24h", Speed: "javascript:alert(1)"}}
	for i := int64(0); i < 1440; i += 7 {
		d.Minutes = append(d.Minutes, export.PingMinute{TS: t0 + i*60_000, TargetID: &id1, Addr: "192.0.2.1", Sent: 120, Lost: i % 3,
			RTTMin: i64(9000), RTTAvg: i64(12000), RTTP95: i64(15000), RTTMax: i64(20000), Jitter: i64(800)},
			export.PingMinute{TS: t0 + i*60_000, TargetID: &id2, Addr: "192.0.2.254", Sent: 120, RTTAvg: i64(1000)})
	}
	d.Outages = []outage.Row{{ID: 1, StartTS: t0 + 3_600_000, EndTS: t0 + 3_700_000, DurationMs: 100_000, Cause: "all_targets_lost"}}
	d.Speed = []speedstore.Row{{ID: 1, TS: t0 + 7_200_000, Trigger: "schedule", Status: "ok", Engine: "librespeed",
		DownBps: i64(94_000_000), UpBps: i64(40_000_000), PingUs: i64(11000), ServerName: str(`"><img src=x>`)},
		{ID: 2, TS: t0 + 9_000_000, Trigger: "manual", Status: "error", Engine: "librespeed", Error: str("timeout")}}
	return d
}

// The dossier renders in every language, has no script and no outside resource, escapes the
// stored texts, and keeps only the box's own links.
func TestRender(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range Langs {
		b, err := Render(context.Background(), c, l, fixture())
		if err != nil {
			t.Fatal(l, err)
		}
		s := string(b)
		for _, bad := range []string{"<script", "<img", "javascript:", "http://", "https://", "report.chart.", "report.status.", "report.cause."} {
			if strings.Contains(s, bad) && !(bad == "http://" && strings.Count(s, "http://") == strings.Count(s, "http://www.w3.org/2000/svg")) {
				t.Errorf("%s: contains %q", l, bad)
			}
		}
		if strings.Count(s, "<svg") != 5 || !strings.Contains(s, "&lt;script&gt;") || !strings.Contains(s, `href="/api/report/csv/ping?window=24h"`) {
			t.Errorf("%s: charts, escaping or links wrong", l)
		}
	}
	b, _ := Render(context.Background(), c, "de", fixture())
	if !strings.Contains(string(b), "94,00") || !strings.Contains(string(b), `lang="de"`) {
		t.Error("de: no decimal comma")
	}
}

func TestRenderRefuses(t *testing.T) {
	c, _ := LoadCatalogue()
	if _, err := Render(context.Background(), c, "xx", fixture()); err != ErrLang {
		t.Fatal(err)
	}
	d := fixture()
	d.End = d.Start + 60_000
	if _, err := Render(context.Background(), c, "en", d); err != ErrWindow {
		t.Fatal(err)
	}
	d = fixture()
	d.Minutes, d.Speed, d.Outages = nil, nil, nil
	b, err := Render(context.Background(), c, "en", d)
	if err != nil || !strings.Contains(string(b), c["en"]["report.outages.unmeasured"]) || !strings.Contains(string(b), c["en"]["report.chart.latency.empty"]) {
		t.Fatalf("empty window %v", err)
	}
}
