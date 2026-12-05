//go:build !router

package ooni

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidTarget(t *testing.T) {
	for in, want := range map[string]string{"": "", "example.com": "https://example.com", " https://example.com/a?b=1 ": "https://example.com/a?b=1",
		"http://93.184.215.14/": "http://93.184.215.14/", "https://[2606:2800:21f:cb07:6820:80da:af6b:8b2c]/": "https://[2606:2800:21f:cb07:6820:80da:af6b:8b2c]/"} {
		if got, err := ValidTarget(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"-i", "--help", "https://example.com/ x", "https://example.com/;id", "https://exa`mple.com",
		"ftp://example.com", "file:///etc/passwd", "gopher://example.com", "https://user:pw@example.com",
		"https://localhost/", "https://LOCALHOST./", "https://127.0.0.1/", "https://127.1/", "https://2130706433/", "https://0x7f.1/",
		"https://10.0.0.1/", "https://192.168.1.1/", "https://169.254.169.254/", "https://[::1]/", "https://[fe80::1%25eth0]/",
		"https://[fd00::1]/", "https://[::ffff:127.0.0.1]/", "https://0.0.0.0/", "https://100.64.0.1/", "https://240.0.0.1/",
		"https://224.0.0.1/", "https://printer.local/", "https://nas.internal/", "https://router.lan/", "https://intranet/",
		"https://x.home.arpa/", "https://é.example/", "https://example.com/\x00", strings.Repeat("a", TargetMax) + ".com"} {
		if got, err := ValidTarget(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestValidGroups(t *testing.T) {
	if !ValidGroups(ScheduledGroups()) || !ValidGroups(Groups()) {
		t.Fatal("the own lists refused")
	}
	for _, bad := range [][]string{nil, {}, {"performance"}, {"im", "im"}, {"websites", "im", "middlebox", "circumvention", "im"}} {
		if ValidGroups(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

const (
	lineWeb  = `{"test_name":"web_connectivity","input":"https://example.com/","measurement_start_time":"2026-12-04 17:06:02","probe_asn":"AS64500","probe_cc":"ZZ","probe_ip":"127.0.0.1","extra":{"x":1},"test_keys":{"blocking":%s,"accessible":true}}`
	lineTg   = `{"test_name":"telegram","input":null,"measurement_start_time":"2026-12-04 17:07:00","probe_asn":"AS64500","probe_cc":"ZZ","test_keys":{"telegram_http_blocking":false,"telegram_tcp_blocking":true,"telegram_web_status":"ok"}}`
	lineSig  = `{"test_name":"signal","input":null,"measurement_start_time":"2026-12-04 17:08:00","probe_asn":"AS64500","probe_cc":"ZZ","test_keys":{"signal_backend_status":"ok"}}`
	lineHHFM = `{"test_name":"http_header_field_manipulation","input":null,"measurement_start_time":"2026-12-04 17:09:00","probe_asn":"AS64500","probe_cc":"ZZ","test_keys":{"tampering":{"total":false,"header_name_capitalization":true}}}`
)

func web(blocking string) string { return strings.Replace(lineWeb, "%s", blocking, 1) }

// TestParseReportBreakdown: the outcome and blocking type of each experiment, and the counts.
func TestParseReportBreakdown(t *testing.T) {
	in := strings.Join([]string{web(`false`), web(`"dns"`), web(`"http-diff"`), web(`null`), lineTg, lineSig, lineHHFM, ""}, "\n")
	ms, err := ParseReport(strings.NewReader(in))
	if err != nil || len(ms) != 7 {
		t.Fatalf("%v %d", err, len(ms))
	}
	s := Summarize(ms)
	if s.Total != 7 || s.Anomalies != 4 || s.Failed != 1 || s.Categories["dns"] != 1 || s.Categories["http-diff"] != 1 ||
		s.Categories["telegram"] != 1 || s.Categories["http_header_field_manipulation"] != 1 || s.Tests["web_connectivity"] != 4 ||
		s.ASN != "AS64500" || s.CC != "ZZ" {
		t.Fatalf("%+v", s)
	}
	if ms[0].Input != "https://example.com/" || ms[0].Start.Format("15:04:05") != "17:06:02" {
		t.Fatalf("%+v", ms[0])
	}
}

func TestParseReportRefusals(t *testing.T) {
	for _, bad := range []string{
		`{}`, `[]`, `null`, web(`false`) + `{}`,
		strings.Replace(web(`false`), "web_connectivity", "ndt", 1),
		strings.Replace(web(`false`), "AS64500", "64500", 1),
		strings.Replace(web(`false`), `"ZZ"`, `"zz"`, 1),
		strings.Replace(web(`false`), "2026-12-04 17:06:02", "yesterday", 1),
		strings.Replace(web(`false`), "https://example.com/", `\u001b[31m`, 1),
		web(`"<script>"`), web(`1`), web(`"dns"`)[:40],
		strings.Replace(lineHHFM, `{"total":false,"header_name_capitalization":true}`, `"yes"`, 1),
		strings.Replace(web(`false`), `"test_keys":{"blocking":false,"accessible":true}`, `"test_keys":[]`, 1),
		strings.Replace(web(`false`), "https://example.com/", strings.Repeat("a", TargetMax+1), 1),
	} {
		if _, err := ParseReport(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %.120q", bad)
		}
	}
	if _, err := ParseReport(strings.NewReader(strings.Repeat(lineSig+"\n", MeasurementMax+1))); err == nil {
		t.Error("more measurements than the bound accepted")
	}
	if _, err := ParseReport(strings.NewReader(`{"x":"` + strings.Repeat("a", LineMax) + `"}`)); err == nil {
		t.Error("a line over the bound accepted")
	}
}

func TestRunRecord(t *testing.T) {
	ok := `{"id":"20261206T033000Z","groups":["websites","im"],"target":false,"upload":false,"outcome":"ok","started_utc":"2026-12-06T03:30:00Z","ended_utc":"2026-12-06T03:50:00Z","version":"v3.31.1"}`
	if _, err := ParseRun([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(ok, "20261206T033000Z", "../x", 1), strings.Replace(ok, `"ok"`, `"great"`, 1),
		strings.Replace(ok, `"im"]`, `"im","im"]`, 1), strings.Replace(ok, `"version"`, `"x":1,"version"`, 1), ok + "{}",
		strings.Replace(ok, "2026-12-06T03:50:00Z", "later", 1)} {
		if _, err := ParseRun([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RunName("20261206T033000Z")), []byte(ok), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ReportName("20261206T033000Z", "web_connectivity")), []byte(web(`"dns"`)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, ReportName("20261206T033000Z", "whatsapp"))); err != nil {
		t.Fatal(err)
	}
	f := Folder{Path: dir}
	runs, err := f.Runs(5)
	if err != nil || len(runs) != 1 {
		t.Fatalf("%v %+v", err, runs)
	}
	if _, err := f.Measurements(runs[0]); err == nil {
		t.Fatal("a link in the reports folder was followed")
	}
}

func FuzzParseReport(f *testing.F) {
	for _, s := range []string{web(`false`), web(`"dns"`), lineTg, lineSig, lineHHFM} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		ms, err := ParseReport(strings.NewReader(string(b)))
		if err != nil {
			return
		}
		for _, m := range ms {
			if !KnownExperiment(m.Test) || !printable(m.Input) || len(m.Input) > TargetMax {
				t.Fatalf("%+v", m)
			}
			if m.Outcome == OutcomeAnomaly && m.Category == "" || m.Outcome != OutcomeAnomaly && m.Category != "" {
				t.Fatalf("%+v", m)
			}
		}
	})
}

func FuzzParseRun(f *testing.F) {
	f.Add([]byte(`{"id":"20261206T033000Z","groups":["im"],"target":false,"upload":false,"outcome":"ok","started_utc":"2026-12-06T03:30:00Z","ended_utc":"2026-12-06T03:50:00Z","version":"v3.31.1"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRun(b)
		if err == nil && (!ValidID(r.ID) || !ValidGroups(r.Groups) || filepath.Base(RunName(r.ID)) != RunName(r.ID)) {
			t.Fatalf("%+v", r)
		}
	})
}

func FuzzValidTarget(f *testing.F) {
	f.Add("https://example.com/")
	f.Add("127.1")
	f.Fuzz(func(t *testing.T, s string) {
		u, err := ValidTarget(s)
		if err != nil || u == "" {
			return
		}
		if strings.HasPrefix(u, "-") || strings.ContainsAny(u, " \t\n'\"`$;|&<>") || !(strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			t.Fatalf("%q -> %q", s, u)
		}
		if again, err := ValidTarget(u); err != nil || again != u {
			t.Fatalf("not stable: %q -> %q -> %q", s, u, again)
		}
	})
}
