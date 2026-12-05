//go:build !router

package pages

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// send stores one more upload of the test box.
func send(t *testing.T, h *Handler, body string) { sendAt(t, h, body, now) }

func sendAt(t *testing.T, h *Handler, body string, at int64) {
	t.Helper()
	in, ref := wire.ParseIngest([]byte(body), wire.Options{Limits: wire.IngestLimits(), NowMs: at})
	if ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, ref, err := h.o.Store.Ingest(store.Who{Token: "t1", MaxBoxes: 1, NowMs: at}, in); err != nil || ref != wire.RefNone {
		t.Fatal(err, ref.Code())
	}
}

func post(h http.Handler, target, origin string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:"+pass)))
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The figure cards: two tests with a result (the LAN iPerf3 test and rows without a status
// left out), one failed, the
// averages of what was measured, "--" for what was not, the 80% line of the contract.
func TestFigureCards(t *testing.T) {
	h := newHandler(t)
	send(t, h, `{"box_uid": "`+uid+`", "isp": {"contract_down_mbps": 100}, "speedtests": [{"id": 9, "ts": 1799999300000, `+
		`"engine": "iperf3", "status": "ok", "down_bps": 1000, "server_host": "192.168.1.2:5201"}, `+
		`{"id": 10, "ts": 1799999400000, "engine": "rtr", "status": "ok", "down_bps": 90000000, "up_bps": 20000000, "ping_us": 12000}, `+
		`{"id": 11, "ts": 1799999500000, "engine": "ookla", "status": "ok", "down_bps": 75000000}, `+
		`{"id": 12, "ts": 1799999600000, "engine": "rtr", "status": "error"}]}`)
	body := get(h, "/box/"+uid+"?lang=en", pass).Body.String()
	for _, want := range []string{"Last 30 days", "<b>2</b>", "<b>1</b>", "82.5 Mbit/s", "20.0 Mbit/s", "12.0 ms",
		"100.0 / -- Mbit/s", "Below 80% of the subscribed download", "<b>1 / 2</b>", "has not shared", "/box/" + uid + "/command"} {
		if !strings.Contains(body, want) {
			t.Errorf("box page misses %q", want)
		}
	}
	if strings.Contains(body, "<b>3</b>") {
		t.Error("the LAN test was counted")
	}
}

// The diagnostics page: the newest report by default, an older one by ts, an unknown ts falls
// back to the newest, the text escaped; a box without reports is 404.
func TestDiagnosticsPage(t *testing.T) {
	h := newHandler(t)
	if w := get(h, "/box/"+uid+"/diagnostics", pass); w.Code != http.StatusNotFound {
		t.Fatalf("no reports: %d", w.Code)
	}
	send(t, h, `{"box_uid": "`+uid+`", "share_diagnostics": true, "diagnostics": {"ts": 1799990000000, "markdown": "# old"}}`)
	sendAt(t, h, `{"box_uid": "`+uid+`", "share_diagnostics": true, "diagnostics": {"ts": 1799995000000, "markdown": "<script>x</script>"}}`,
		now+86_400_000)
	w := get(h, "/box/"+uid+"/diagnostics?lang=en", pass)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "&lt;script&gt;") || strings.Contains(w.Body.String(), "<script>") {
		t.Fatalf("newest: %d %s", w.Code, w.Body.String())
	}
	if b := get(h, "/box/"+uid+"/diagnostics?ts=1799990000000", pass).Body.String(); !strings.Contains(b, "# old") {
		t.Fatal("older report by ts")
	}
	if b := get(h, "/box/"+uid+"/diagnostics?ts=5", pass).Body.String(); !strings.Contains(b, "&lt;script&gt;") {
		t.Fatal("unknown ts")
	}
	if b := get(h, "/box/"+uid+"?lang=en", pass).Body.String(); !strings.Contains(b, "Earlier reports: 1") {
		t.Fatal("box page link")
	}
	if w := get(h, "/box/nmb-abcd-efgh-jkmp/diagnostics", pass); w.Code != http.StatusNotFound {
		t.Fatalf("another box: %d", w.Code)
	}
}

// The command page: remote control off refuses; on, a command of the fixed list is queued and
// listed; a foreign or missing Origin, a kind or engine outside the list, a bad server id and
// a POST anywhere else are refused and queue nothing.
func TestCommandPage(t *testing.T) {
	h := newHandler(t)
	target, origin := "/box/"+uid+"/command?lang=en", "http://example.com"
	speed := url.Values{"kind": {"speedtest"}, "engine": {"rtr"}, "server_id": {"1234"}}
	if w := post(h, target, origin, speed); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "remote control is off") {
		t.Fatalf("remote off: %d", w.Code)
	}
	if b := get(h, target, pass).Body.String(); !strings.Contains(b, "has not allowed remote control") {
		t.Fatal("remote off page")
	}
	send(t, h, `{"box_uid": "`+uid+`", "allow_remote_control": true}`)
	refused := []struct {
		target, origin string
		form           url.Values
		code           int
	}{
		{target, "", speed, 403}, {target, "http://evil.example", speed, 403}, {target, "https://example.com", speed, 403},
		{target, origin, url.Values{"kind": {"reboot"}}, 400}, {target, origin, url.Values{"kind": {"speedtest"}, "engine": {"x"}}, 409},
		{target, origin, url.Values{"kind": {"speedtest"}, "engine": {"rtr"}, "server_id": {"12345678"}}, 400},
		{target, origin, url.Values{"kind": {"speedtest"}, "engine": {"rtr"}, "server_id": {"-1"}}, 400},
		{"/box/" + uid, origin, speed, 405}, {"/box/" + uid + "/diagnostics", origin, speed, 405}, {"/", origin, speed, 405},
		{"/box/nmb-abcd-efgh-jkmp/command", origin, speed, 404},
	}
	for _, c := range refused {
		if w := post(h, c.target, c.origin, c.form); w.Code != c.code {
			t.Errorf("%s %q %v: %d, want %d", c.target, c.origin, c.form, w.Code, c.code)
		}
	}
	if rows, _ := h.o.Store.Commands(uid); len(rows) != 0 {
		t.Fatalf("a refused post queued %v", rows)
	}
	w := post(h, target, origin, speed)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Command queued.") || !strings.Contains(w.Body.String(), "queued") {
		t.Fatalf("queue: %d %s", w.Code, w.Body.String())
	}
	rows, _ := h.o.Store.Commands(uid)
	if len(rows) != 1 || rows[0].Kind != "speedtest" || rows[0].Args != `{"engine":"rtr","server_id":1234}` {
		t.Fatalf("%+v", rows)
	}
	for range 19 {
		post(h, target, origin, url.Values{"kind": {"upload"}})
	}
	if w := post(h, target, origin, url.Values{"kind": {"upload"}}); w.Code != http.StatusConflict {
		t.Fatalf("21st waiting command: %d", w.Code)
	}
}

// The new pages keep the collector's budget (TestPagesBudget measures the box page).
func TestCSSHasCards(t *testing.T) {
	w := get(newHandler(t), PathCSS, "")
	if !strings.Contains(w.Body.String(), ".card{") || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Fatal("css")
	}
}

// S-13 5.3: the box page marks a box whose rows arrived under ids that were taken.
func TestBoxPageMarksConflicts(t *testing.T) {
	h := newHandler(t)
	send(t, h, `{"box_uid": "`+uid+`", "speedtests": [{"id": 77, "ts": 1799999300000, "engine": "rtr"}]}`)
	if body := get(h, "/box/"+uid+"?lang=en", pass).Body.String(); strings.Contains(body, "rows arrived under ids that were taken; they wait beside the stored rows (row-swap, upload-remove on the server).</b>") {
		t.Fatal("marked without a conflict")
	}
	send(t, h, `{"box_uid": "`+uid+`", "speedtests": [{"id": 77, "ts": 1799999300000, "engine": "ookla"}]}`)
	if body := get(h, "/box/"+uid+"?lang=de", pass).Body.String(); !strings.Contains(body, "1 Zeilen kamen unter bereits vergebenen IDs") {
		t.Fatalf("no mark: %s", body)
	}
}

// The box page lists each waiting row beside the stored row's upload with the server command
// that settles it: row-swap for a speed row, upload-remove --dry-run for a ping hour.
func TestBoxPageListsConflicts(t *testing.T) {
	h := newHandler(t)
	send(t, h, `{"box_uid": "`+uid+`", "speedtests": [{"id": 77, "ts": 1799999300000, "engine": "rtr"}]}`)
	if body := get(h, "/box/"+uid+"?lang=en", pass).Body.String(); strings.Contains(body, "row-swap "+uid) {
		t.Fatal("listed without a conflict")
	}
	send(t, h, `{"box_uid": "`+uid+`", "speedtests": [{"id": 77, "ts": 1799999300000, "engine": "<b>x"}]}`)
	ping := `{"box_uid": "` + uid + `", "ping_hours": [{"hour": 1799996400000, "target": "192.0.2.53", "sent": %d, "lost": 1}]}`
	send(t, h, fmt.Sprintf(ping, 60))
	send(t, h, fmt.Sprintf(ping, 61))
	body := get(h, "/box/"+uid+"?lang=fr", pass).Body.String()
	for _, want := range []string{"Arrivée avec l&#39;envoi", "speedtest 77", "row-swap " + uid + " speedtest 77 --yes",
		"ping_hour 1799996400000 192.0.2.53", "upload-remove " + uid + " --upload 5 --dry-run"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "<b>x") {
		t.Fatal("a waiting row's value reached the page unescaped")
	}
}
