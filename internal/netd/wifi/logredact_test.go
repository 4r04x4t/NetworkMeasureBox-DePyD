//go:build !router

package wifi

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/testbed/reserved"
)

type wpaRedactCase struct {
	name     string
	in       string
	forbid   []string
	required []string
}

func wpaRedactCases() []wpaRedactCase {
	mac1, mac2 := reserved.MAC(1, 0, 1), reserved.MAC(1, 0, 2)
	return []wpaRedactCase{
		{"single_quoted_ssid", "wlan0: Trying to associate with SSID 'example_wifi'\n", []string{"example_wifi"}, []string{"wlan0: Trying to associate with SSID '<redacted>'\n"}},
		{"bssid_and_ssid_equals", "wlan0: Trying to associate with " + mac1 + " (SSID='guest_net' freq=5180 MHz)\n", []string{mac1, "guest_net"}, []string{"(SSID='[REDACTED_PERSONAL]' freq=5180 MHz)", "[MAC-LOCAL-01]"}},
		{"associated_bssid", "wlan0: Associated with " + mac1 + "\n", []string{mac1}, []string{"wlan0: Associated with [MAC-LOCAL-01]\n"}},
		{"disconnected_bssid", "wlan0: CTRL-EVENT-DISCONNECTED bssid=" + mac2 + " reason=3 locally_generated=1\n", []string{mac2}, []string{"bssid=[MAC-LOCAL-01]", "reason=3 locally_generated=1"}},
		{"group_rekeying_tag", "wlan0: RSN: Group rekeying completed with " + mac1 + " [GTK=CCMP]\n", []string{mac1}, []string{"[MAC-LOCAL-01]", "[GTK=CCMP]"}},
		{"escaped_and_double", `wlan0: Trying to associate with SSID 'bob\'s_net' and ssid "office_5g"` + "\n", []string{"bob", "office_5g"}, []string{"SSID '<redacted>'", `ssid "<redacted>"`}},
	}
}

func checkWPALogCase(t *testing.T, tc wpaRedactCase) {
	t.Helper()
	var dst bytes.Buffer
	w := newWPALogWriter(&dst)
	if _, err := w.Write([]byte(tc.in)); err != nil {
		t.Fatal(err)
	}
	got := dst.String()
	for _, bad := range tc.forbid {
		if strings.Contains(got, bad) {
			t.Errorf("leaked %q in %q", bad, got)
		}
	}
	for _, want := range tc.required {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestWPALogRedaction(t *testing.T) {
	for _, tc := range wpaRedactCases() {
		t.Run(tc.name, func(t *testing.T) {
			checkWPALogCase(t, tc)
		})
	}
}

func TestWPALogWriterBufferingAndBounds(t *testing.T) {
	mac1 := reserved.MAC(1, 0, 1)
	var dst bytes.Buffer
	w := newWPALogWriter(&dst)
	part1 := "wlan0: Trying to associate with "
	part2 := "SSID 'example_wifi'\r\nwlan0: Associated with " + mac1
	_, _ = w.Write([]byte(part1))
	if dst.Len() != 0 {
		t.Fatalf("flushed partial line early: %q", dst.String())
	}
	_, _ = w.Write([]byte(part2))
	w.Flush()
	got := dst.String()
	if strings.Contains(got, "example_wifi") || strings.Contains(got, mac1) || strings.Contains(got, "\r") {
		t.Fatalf("unexpected leakage or CR in %q", got)
	}
	if !strings.Contains(got, "SSID '<redacted>'\n") || !strings.Contains(got, "[MAC-LOCAL-01]") {
		t.Fatalf("missing redacted markers in %q", got)
	}

	dst.Reset()
	long := strings.Repeat("x", maxWPALine+64)
	_, _ = w.Write([]byte(long))
	if dst.Len() < maxWPALine {
		t.Fatalf("long line without newline was not bounded/flushed: dst=%d", dst.Len())
	}
	w.Flush()
	if dst.Len() < len(long) {
		t.Fatalf("remaining bytes not flushed: got=%d want>=%d", dst.Len(), len(long))
	}
}
