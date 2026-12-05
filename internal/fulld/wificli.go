//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
)

// WifiSystem is nmbd --wifi VERB on the real machine (brief N-07).
func WifiSystem(verb string, stdout, stderr io.Writer) int {
	return Wifi(realMachine().getuid(), netdDial, clock.New(nil, nil), verb, stdout, stderr)
}

// Wifi runs one station command: 0 netd answered without an error, 1 refused (a reason code on
// stderr). The answer is the station's state as one JSON line; it holds no password.
func Wifi(uid int, dial netdsvc.Dial, clk clock.Clock, verb string, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "wifi: refused: %s\n", reason)
		return 1
	}
	if uid != rootUID {
		return refuse("root only")
	}
	ctx := context.Background()
	if g, ok := strings.CutPrefix(verb, "guest-"); ok {
		return guestCLI(ctx, dial, clk, g, stdout, refuse)
	}
	var out any
	if verb == "status" {
		st, err := netdsvc.CallWifi(ctx, dial, clk)
		if err != nil {
			return refuse("netd_unreachable")
		}
		out = st.Station
	} else {
		a, err := netdsvc.CallWifiOp(ctx, dial, clk, "wifi."+verb)
		if err != nil {
			return refuse("netd_unreachable")
		}
		if a.Error != "" {
			_ = json.NewEncoder(stdout).Encode(a.Station)
			return refuse(a.Error)
		}
		out = a.Station
	}
	if err := json.NewEncoder(stdout).Encode(out); err != nil {
		return 1
	}
	return 0
}

// guestCLI runs one guest receiver verb (GAPS-6 item 1): its answer as one JSON line.
func guestCLI(ctx context.Context, dial netdsvc.Dial, clk clock.Clock, verb string, stdout io.Writer, refuse func(string) int) int {
	a, err := netdsvc.CallGuest(ctx, dial, clk, netdsvc.WifiRequest{Op: "guest." + verb})
	if err != nil {
		return refuse("netd_unreachable")
	}
	if err := json.NewEncoder(stdout).Encode(a); err != nil {
		return 1
	}
	if a.Error != "" {
		return refuse(a.Error)
	}
	return 0
}
