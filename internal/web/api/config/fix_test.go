//go:build !router

package config_test

import (
	"nmb/internal/testbed/tier"
	"strings"
	"testing"
	"time"
)

// M1: of saves at one time exactly one goes on; the others are 409 busy and nothing waits.
func TestS02d_ConcurrentSavesOneWrite(t *testing.T) {
	b := newBed(t, rootConf)
	b.st.inWrite, b.st.release = make(chan struct{}), make(chan struct{})
	b.clk.Advance(10 * time.Second)
	first := make(chan answer, 1)
	body := `{"iperf_port":5300,"current_password":"` + password + `"}`
	go func() { first <- b.do("POST", "/api/config", body) }()
	<-b.st.inWrite // the first save holds the lock, inside its write
	for i := range 4 {
		done := make(chan answer, 1)
		go func() { done <- b.do("POST", "/api/config", body) }()
		select {
		case a := <-done:
			if a.status != 409 || a.code(t) != "busy" {
				t.Fatalf("save %d: %d %s", i, a.status, a.body)
			}
		case <-tier.RealDeadline(t, 30*time.Second).Done(): // hang guard only
			t.Fatalf("save %d waited for the first", i)
		}
	}
	close(b.st.release)
	if a := <-first; a.status != 200 || b.st.writes != 1 {
		t.Fatalf("first: %d %s, writes %d", a.status, a.body, b.st.writes)
	}
}

// M5: the effective value of a locked key is no change and not refused; a real change is.
func TestS02d_LockedEqualIsNoChange(t *testing.T) {
	b := newBed(t, rootConf+"bidir = true\n")
	if a := b.set(`"iperf_direction":"both","iperf_port":5300`); a.status != 200 ||
		!strings.Contains(string(a.body), `"saved_keys":["iperf_port"]`) {
		t.Fatalf("equal locked value: %d %s", a.status, a.body)
	}
	if a := b.set(`"iperf_direction":"download"`); a.status != 400 || !strings.Contains(string(a.body), "locked_by_file") {
		t.Fatalf("locked change: %d %s", a.status, a.body)
	}
}

// M6: a key the web may not write, sent under its F-04a name, is 403, not unknown_field.
func TestS02d_ForbiddenByF04aName(t *testing.T) {
	b := newBed(t, rootConf)
	for body, key := range map[string]string{`"iperf.protocol":"udp"`: "iperf.protocol", `"iperf.bidir":true`: "iperf.bidir",
		`"clear":["network.mode"]`: "network.mode"} {
		a := b.set(body)
		if a.status != 403 || a.errorOf(t)["params"].(map[string]any)["key"] != key {
			t.Fatalf("%s: %d %s", body, a.status, a.body)
		}
	}
	if a := b.set(`"iperf.target_host":"192.0.2.1"`); a.status != 400 || a.code(t) != "unknown_field" {
		t.Fatalf("a web key under its F-04a name: %d %s", a.status, a.body)
	}
}
