//go:build !router

package maint

import "slices"

// The factory reset's root part (package RESET). nmbd clears what it owns itself (its settings
// files, its own login file, the history marker) and then asks this helper, which removes only
// the root-owned files of the parts the owner ticked, from the fixed table below, restarts the
// services that hold them and last restarts nmbd, which starts with the defaults.

// Parts of a factory reset the owner may tick.
const (
	PartLogin = "login" // root's web login file: the box goes back to admin/admin with the forced change
	PartBot   = "bot"   // the Telegram bot's secret
	PartVPN   = "vpn"   // the WireGuard and OpenVPN keys, peers and settings
)

// DaemonUnit is nmbd's unit; only a factory reset restarts it (without waiting: the helper's own
// start came from nmbd's request).
const DaemonUnit = "nmbd.service"

// Reasons of a factory reset.
const (
	ReasonRemove = "remove_failed"
)

// ResetParts is the closed list of parts.
func ResetParts() []string { return []string{PartLogin, PartBot, PartVPN} }

// ClearOK checks the form: every part known and named once (an empty list is a reset of nmbd's files only).
func ClearOK(parts []string) bool {
	if len(parts) > len(ResetParts()) {
		return false
	}
	for i, p := range parts {
		if !slices.Contains(ResetParts(), p) || slices.Contains(parts[:i], p) {
			return false
		}
	}
	return true
}

// ResetFiles are the fixed files of part; nothing for an unknown part.
func ResetFiles(part string) []string {
	switch part {
	case PartLogin:
		return []string{"/etc/nmb/web-login"}
	case PartBot:
		return []string{"/etc/nmb/bot-secret"}
	case PartVPN:
		return []string{"/var/lib/nmb-wg/server.key", "/var/lib/nmb-wg/peers.json", "/var/lib/nmb-wg/settings.json",
			"/var/lib/nmb-ovpn/settings.json", "/var/lib/nmb-ovpn/clients.json", "/var/lib/nmb-ovpn/server.conf"}
	}
	return nil
}

// resetUnits are the services that read part's files at their start.
func resetUnits(part string) []string {
	switch part {
	case PartBot:
		return []string{"nmb-bot.service"}
	case PartVPN:
		return []string{"nmb-wg.service", "nmb-ovpn.service"}
	}
	return nil
}

// ResetUnitAllowed reports whether u is restarted by a factory reset (nmbd or a part's service).
func ResetUnitAllowed(u string) bool {
	if u == DaemonUnit {
		return true
	}
	for _, p := range ResetParts() {
		if slices.Contains(resetUnits(p), u) {
			return true
		}
	}
	return false
}

// ResetFileAllowed reports whether path is a file of a part.
func ResetFileAllowed(path string) bool {
	for _, p := range ResetParts() {
		if slices.Contains(ResetFiles(p), path) {
			return true
		}
	}
	return false
}

// factoryReset removes each part's files, restarts the part's services when they run (a failure
// there is no failure of the reset: the files are gone) and then nmbd. A file that cannot be
// removed stops the reset before nmbd is restarted.
func (a *Applier) factoryReset(parts []string) (string, string) {
	for _, p := range parts {
		for _, f := range ResetFiles(p) {
			if a.Sys.RemoveFile(f) != nil {
				return "failed", ReasonRemove
			}
		}
	}
	for _, p := range parts {
		for _, u := range resetUnits(p) {
			_ = a.Sys.ResetRestart(u)
		}
	}
	if a.Sys.ResetRestart(DaemonUnit) != nil {
		return "failed", ReasonRestart
	}
	return "done", ""
}
