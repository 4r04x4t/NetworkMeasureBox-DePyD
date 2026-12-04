//go:build !router

package main

import (
	"strings"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/maint"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// MISC-B5: the boot file's key check: a secret by class or by name is refused, an unknown key
// and a bad value too; a plain key with a good value passes. The journal line names keys only.
func TestBootCheck(t *testing.T) {
	c := bootCheck(schema.Load())
	for name, want := range map[string]string{
		"network.wifi_psk|longenoughpassword": maint.BootCodeSecret, "duckdns.token|abc": maint.BootCodeSecret,
		"nosuch.key|1": maint.BootCodeUnknown, "iperf.duration|abc": maint.BootCodeInvalid, "iperf.duration|20": "",
	} {
		k, v, _ := strings.Cut(name, "|")
		if got := c(k, v); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	line := bootAudit(&maint.BootReport{Path: "/boot/nmb.conf", Result: "imported", Keys: []string{"iperf.duration"}, Refused: []string{"network.wifi_psk:secret"}})
	if line != "nmb-maint-apply: boot_config path=/boot/nmb.conf result=imported keys=iperf.duration refused=network.wifi_psk:secret" {
		t.Fatal(line)
	}
}
