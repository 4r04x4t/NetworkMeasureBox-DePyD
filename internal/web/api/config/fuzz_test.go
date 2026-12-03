//go:build !router

package config_test

import (
	"strings"
	"testing"

	"nmb/internal/config/speedconf"
)

// FuzzS02d_ChangeSet: any config.set body is answered with a code of F-04e 4.8, never a 5xx of
// the box; nothing is written unless the answer is 200; what is written is an override the
// reader takes whole; no refusal carries the password.
func FuzzS02d_ChangeSet(f *testing.F) {
	for _, s := range []string{`{"iperf_port":5300,"current_password":"` + password + `"}`,
		`{"clear":["iperf_port"],"current_password":"` + password + `"}`, `{"iperf_target_host":"192.0.2.9","current_password":"x"}`,
		`{"iperf.auto_direction":"upload","speedtest.daily_data_limit_mb":1.5e3,"current_password":"` + password + `"}`,
		`{"iperf_protocol":"udp"}`, `[]`, `{"clear":[1]}`, `{"iperf_port":{"a":1}}`} {
		f.Add(s)
	}
	b := newBed(f, "[web]\nenabled = true\nactions = all\n")
	table := speedconf.NewWebTable(limits)
	f.Fuzz(func(t *testing.T, body string) {
		b.t = t // helpers report to this run
		b.clk.Advance(11e9)
		writes := b.st.writes
		a := b.do("POST", "/api/config", body)
		if a.status >= 500 && a.status != 503 {
			t.Fatalf("%q: %d %s", body, a.status, a.body)
		}
		if a.status != 200 && b.st.writes != writes {
			t.Fatalf("%q: refused (%d) but written", body, a.status)
		}
		if a.status >= 400 && strings.Contains(string(a.body), password) {
			t.Fatalf("%q: the password in %s", body, a.body)
		}
		if data := b.st.file(); data != "" {
			if _, _, code := table.Parse([]byte(data)); code != "" {
				t.Fatalf("%q: written override %q refused by the reader: %s", body, data, code)
			}
		}
	})
}
