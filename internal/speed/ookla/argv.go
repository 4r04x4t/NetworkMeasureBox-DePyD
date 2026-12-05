//go:build !router

package ookla

import (
	"path/filepath"
	"strconv"
)

// maxServerID is the largest server id passed on (brief 4.3: 1..2147483647).
const maxServerID = 1<<31 - 1

// argv is the fixed argument list (brief 4.3, T-M10-08), built from typed values only and
// never through a shell; the accept flags are passed only because New checked a valid
// acceptance for this version. No -v (its log lines could carry addresses), no multi-server.
func argv(iface string, serverID uint32) []string {
	a := []string{"--format=json", "--progress=no", "--accept-license", "--accept-gdpr"}
	if ValidIface(iface) {
		a = append(a, "--interface="+iface)
	}
	if serverID >= 1 && serverID <= maxServerID {
		a = append(a, "--server-id="+strconv.FormatUint(uint64(serverID), 10))
	}
	return a
}

// ValidIface checks the form: a Linux interface name (1..15 bytes, no '/', no space, no control, not "." or "..").
func ValidIface(s string) bool {
	if s == "" || len(s) > 15 || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '/' || c == '=' || c >= 0x7f {
			return false
		}
	}
	return true
}

// env is the whole environment of the program (brief 4.3): nothing of NMB's own passes.
func env(home, tmp string) []string {
	return []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "TMPDIR=" + tmp, "LANG=C"}
}
