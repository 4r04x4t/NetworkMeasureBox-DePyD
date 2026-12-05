//go:build !router

package main

import (
	"errors"
	"strings"
)

// The Wi-Fi station command of the full build (brief N-07): --wifi scan|connect|disconnect|status,
// root only. nmbd asks nmb-netd; the network is the one of the settings file. The guest receiver
// (GAPS-6 item 1) has the same verbs with a guest- prefix and guest-probe; its network is
// [guest_wifi] (a join with a passphrase is the web page's, never a command-line argument).

func namesWifi(args []string) bool {
	return len(args) > 0 && (args[0] == "--wifi" || strings.HasPrefix(args[0], "--wifi="))
}

// parseWifi reads exactly one --wifi command.
func parseWifi(args []string) (string, error) {
	verb, given := strings.CutPrefix(args[0], "--wifi=")
	switch {
	case given && len(args) == 1:
	case !given && len(args) == 2:
		verb = args[1]
	default:
		return "", errors.New("--wifi takes one of scan, connect, disconnect, status (or guest-<verb>, guest-probe) and no other option")
	}
	switch verb {
	case "scan", "connect", "disconnect", "status", "guest-scan", "guest-connect", "guest-disconnect", "guest-status", "guest-probe", "guest-on", "guest-off":
		return verb, nil
	}
	return "", errors.New("--wifi is scan, connect, disconnect, status, guest-scan, guest-connect, guest-disconnect, guest-status, guest-probe, guest-on or guest-off")
}
