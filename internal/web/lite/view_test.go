package lite

import (
	"encoding/json"
	"strings"
	"testing"
)

func viewOf(t *testing.T, record string) map[string]string {
	t.Helper()
	v, err := BuildView([]byte(record))
	if err != nil {
		t.Fatalf("%s: %v", record, err)
	}
	out := map[string]string{}
	for k, b := range v {
		out[k] = string(b)
	}
	return out
}

// Honest data: what the record does not carry, or carries in another form, is absent from the
// topics; nothing is made 0 and nothing of a broken text is passed on.
func TestViewLeavesOutWhatIsNotKnown(t *testing.T) {
	v := viewOf(t, `{"state":"ok","as_of_ts":5,"details":{}}`)
	for topic, want := range map[string]string{
		TopicLine: `{"state":"unknown"}`, TopicTargets: `{"list":[]}`, TopicOutage: `{}`, TopicSpeed: `{}`,
		TopicSys: `{"state":"ok"}`, TopicMem: `{"ts":5}`,
	} {
		if v[topic] != want {
			t.Errorf("%s: %s, want %s", topic, v[topic], want)
		}
	}
	v = viewOf(t, `{"state":"<b>","as_of_ts":1795874585000,"version":"1.0","errors":[{"code":"probe_unavailable"},{"code":"x y"}],
		"details":{"line":"DOWN!","uptime_s":-4,"rss_kb":"12","clock_synced":"yes","probe_targets":3,
		"probe_1":"192.0.2.1 sent 10 lost 11","probe_2":"<img> sent 10 lost 1","probe_3":"2001:db8::1 sent 10 lost 1 rtt_us 1/2/3 jitter_us x",
		"outage_current":"yesterday all_targets_lost lost_timeout 1 lost_unsendable 2","outage_last":"2026-11-28T13:10:00Z -5 ms all_targets_lost",
		"outages_today":"outages many","speed_last_status":"OK!","speed_state":"idle","revision":"<script>","probe_store":"usb"}}`)
	for topic, want := range map[string]string{
		TopicLine:    `{"state":"unknown"}`,
		TopicTargets: `{"list":[{"n":1},{"n":2},{"n":3,"addr":"2001:db8::1","sent":10,"lost":1}]}`,
		TopicOutage:  `{}`,
		TopicSpeed:   `{"state":"idle"}`,
		TopicSys:     `{"state":"unknown","errors":["probe_unavailable"],"version":"1.0","store":"usb"}`,
		TopicMem:     `{"ts":1795874585000}`,
	} {
		if v[topic] != want {
			t.Errorf("%s: %s, want %s", topic, v[topic], want)
		}
	}
}

// The line's "since": down since the open outage's start; up since the last outage's end; with
// no outage, the daemon's start time, and that only from a synced clock.
func TestViewLineSince(t *testing.T) {
	for name, c := range map[string]struct{ details, want string }{
		"down":           {`"line":"down","outage_current":"2026-11-28T14:03:00Z all_targets_lost lost_timeout 4 lost_unsendable 0","outage_last":"2026-11-28T13:10:00Z 42500 ms all_targets_lost"`, `{"state":"down","since_ts":1795874580000}`},
		"up after":       {`"line":"up","outage_last":"2026-11-28T13:10:00Z 42500 ms all_targets_lost probe_stopped"`, `{"state":"up","since_ts":1795871442500}`},
		"losing":         {`"line":"losing","outage_last":"2026-11-28T13:10:00Z 42500 ms all_targets_lost"`, `{"state":"losing","since_ts":1795871442500}`},
		"up, none":       {`"line":"up","uptime_s":4100,"clock_synced":true`, `{"state":"up","started_ts":1795870480000}`},
		"up, unsynced":   {`"line":"up","uptime_s":4100,"clock_synced":false`, `{"state":"up"}`},
		"up, sync unset": {`"line":"up","uptime_s":4100`, `{"state":"up"}`},
		"unknown":        {`"line":"unknown","outage_last":"2026-11-28T13:10:00Z 42500 ms all_targets_lost"`, `{"state":"unknown"}`},
	} {
		v := viewOf(t, `{"state":"ok","as_of_ts":1795874585000,"details":{`+c.details+`}}`)
		if v[TopicLine] != c.want {
			t.Errorf("%s: %s, want %s", name, v[TopicLine], c.want)
		}
	}
	// the start time does not move with every record: one second later it is the same value
	a := viewOf(t, `{"as_of_ts":1795874585000,"details":{"line":"up","uptime_s":4100,"clock_synced":true}}`)
	b := viewOf(t, `{"as_of_ts":1795874586900,"details":{"line":"up","uptime_s":4101,"clock_synced":true}}`)
	if a[TopicLine] != b[TopicLine] {
		t.Errorf("the line topic changed without a change: %s, %s", a[TopicLine], b[TopicLine])
	}
}

func TestViewRefusesWhatIsNoRecord(t *testing.T) {
	for _, raw := range []string{``, `[]`, `"x"`, `{"details":[]}`, `{"as_of_ts":"x"}`, `{`} {
		if _, err := BuildView([]byte(raw)); err == nil {
			t.Errorf("%q was taken for a record", raw)
		}
	}
}

// FuzzBuildView: no input panics, and every topic of a taken record is valid JSON without a
// control character or an HTML bracket that the record's texts could have carried in.
func FuzzBuildView(f *testing.F) {
	f.Add(`{"state":"ok","as_of_ts":1795874585000,"details":{"line":"up","probe_targets":4,"probe_1":"192.0.2.1 sent 120 lost 0 rtt_us 1/2/3/4 jitter_us 5","outage_last":"2026-11-28T13:10:00Z 42500 ms all_targets_lost","outage_current":"2026-11-28T14:03:00Z all_targets_lost lost_timeout 4 lost_unsendable 0","outages_today":"outages 2 x","speed_last_status":"ok"}}`)
	f.Add(`{"details":{"probe_targets":99999999999,"probe_1":" sent  lost ","line":"<script>"}}`)
	f.Add(`{"errors":[{"code":"a"}],"details":{"uptime_s":9223372036854775807,"clock_synced":true}}`)
	f.Fuzz(func(t *testing.T, raw string) {
		v, err := BuildView([]byte(raw))
		if err != nil {
			return
		}
		for _, topic := range Topics() {
			b := v[topic]
			if !json.Valid(b) {
				t.Fatalf("%s is not JSON: %q", topic, b)
			}
			if topic != TopicSys && strings.ContainsAny(string(b), "<>\x1b") {
				t.Fatalf("%s carries a text of the record: %q", topic, b)
			}
		}
	})
}

func TestSysViewWireGuard(t *testing.T) {
	v := sysOf(record{State: "ok", Details: details{"wg_state": []byte(`"on"`), "wg_peers": []byte(`2`)}})
	if v.WGState != "on" || v.WGPeers == nil || *v.WGPeers != 2 {
		t.Fatalf("got %+v", v)
	}
	v = sysOf(record{State: "ok", Details: details{"wg_state": []byte(`"<b>"`), "wg_peers": []byte(`-1`)}})
	if v.WGState != "" || v.WGPeers != nil {
		t.Fatalf("odd values passed: %+v", v)
	}
}
