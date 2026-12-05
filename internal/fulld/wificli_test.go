//go:build !router

package fulld

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/web/api/netmode"
)

func TestWifiCLIRefusals(t *testing.T) {
	clk := nmbclock.New(nil, nil)
	dial := func(context.Context) (net.Conn, error) { return nil, errors.New("no netd") }
	var out, errOut bytes.Buffer
	if rc := Wifi(1000, dial, clk, "scan", &out, &errOut); rc != 1 || !strings.Contains(errOut.String(), "root only") {
		t.Fatalf("non-root: %d %q", rc, errOut.String())
	}
	for _, verb := range []string{"scan", "status"} {
		errOut.Reset()
		if rc := Wifi(rootUID, dial, clk, verb, &out, &errOut); rc != 1 || !strings.Contains(errOut.String(), "netd_unreachable") {
			t.Fatalf("%s: %d %q", verb, rc, errOut.String())
		}
	}
}

// The page's settings keys are the ones nmb-netd takes.
func TestSettingKeysEqualNetKeys(t *testing.T) {
	if !slices.Equal(netmode.SettingKeys, netdsvc.NetKeys) {
		t.Fatalf("web %v\nnetd %v", netmode.SettingKeys, netdsvc.NetKeys)
	}
}
