//go:build !router

package pages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// The box page's audit section and the log lines page (brief S-13 7.1, 7.2; T-COL-72, -75):
// every chain shown, an audit conflict with the sources of both uploads and the command to run,
// log lines escaped, newest first, filtered.

const chain = "00112233445566778899aabbccddeeff"

func auditTo(t *testing.T, st *store.Store, note, source string) {
	t.Helper()
	line, _ := wire.SealAudit([]byte(`{"seq":1,"ts":1,"action":"check","values":{"r":"` + note + `"},"prev":"` + wire.ZeroHash + `","hash":""}`))
	b, _ := json.Marshal(map[string]any{"protocol": 1, "box_uid": uid, "share_diagnostics": true, "kind": "audit",
		"chain": chain, "first_seq": 1, "lines": []string{string(line)}})
	l, ref := wire.ParseLogs(b)
	if ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, _, err := st.Audit(store.Who{Token: "t1", MaxBoxes: 1, Source: source, NowMs: now}, l); err != nil {
		t.Fatal(err)
	}
}

func TestBoxPageAuditSection(t *testing.T) {
	h := newHandler(t)
	body := get(h, "/box/"+uid, pass).Body.String()
	if !strings.Contains(body, "No audit records from this box.") {
		t.Fatal("no empty audit section")
	}
	auditTo(t, h.o.Store, "forged", "198.51.100.66")
	auditTo(t, h.o.Store, "ok", "192.0.2.10")
	body = get(h, "/box/"+uid, pass).Body.String()
	for _, want := range []string{chain, "audit conflict", "audit-rotate " + uid + " --yes", "198.51.100.66", "192.0.2.10",
		"anyone holding this box"} {
		if !strings.Contains(body, want) {
			t.Errorf("box page misses %q", want)
		}
	}
	if hu := get(h, "/box/"+uid+"?lang=hu", pass).Body.String(); !strings.Contains(hu, "Karbantartási napló") {
		t.Error("the section is not translated")
	}
}

func TestLogsPageEscapesAndFilters(t *testing.T) {
	h := newHandler(t)
	logs, err := logstore.Open(t.TempDir(), logstore.DefaultCaps())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	h.o.Logs = logs
	_, _ = logs.Append(uid, time.UnixMilli(now), [][]byte{[]byte(`{"level":"warn","comp":"web","m":"<script>x</script>"}`),
		[]byte(`{"level":"info","comp":"probe","m":"newest"}`)}, logstore.Quota{})
	body := get(h, "/box/"+uid+"/logs", pass).Body.String()
	if strings.Contains(body, "<script>x") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatal("a line is not escaped")
	}
	if strings.Index(body, "newest") > strings.Index(body, "&lt;script") {
		t.Error("not newest first")
	}
	if f := get(h, "/box/"+uid+"/logs?level=warn", pass).Body.String(); strings.Contains(f, "newest") {
		t.Error("the level filter is not applied")
	}
	if f := get(h, "/box/"+uid+"/logs?level=%3Cx%3E", pass).Body.String(); !strings.Contains(f, "newest") {
		t.Error("a filter outside the code rule is not ignored")
	}
	if w := get(h, "/box/nmb-zzzz-zzzz-zzzz/logs", pass); w.Code != 404 {
		t.Errorf("unknown box: %d", w.Code)
	}
}
