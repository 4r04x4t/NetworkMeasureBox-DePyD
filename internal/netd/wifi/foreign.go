//go:build !router

package wifi

import (
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
)

// Who else may hold the interface (brief N-07, owner's rule 2026-12-04): netd starts its own
// wpa_supplicant only when none of these marks exists. Each is a file the other manager writes
// for the interface it manages:
//
//   - another wpa_supplicant's control socket: /run/wpa_supplicant/<if> (also netplan's and
//     NetworkManager's, which run wpa_supplicant over D-Bus with that folder);
//   - netplan's generated wpa_supplicant file /run/netplan/wpa-<if>.conf and its unit
//     /run/systemd/system/netplan-wpa-<if>.service;
//   - NetworkManager's device state /run/NetworkManager/devices/<ifindex> with managed=true;
//   - a netplan source in /etc/netplan that names the interface under wifis:.
//
// netplan's sources are often root's alone (0600); a Wi-Fi interface it manages always has the
// generated marks in /run, which netd can read.

// Foreign names the manager that holds the interface, or "".
func Foreign(root fs.FS, ifname string, ifindex int) string {
	// a mark that cannot be checked (a folder netd may not search) counts as present
	exists := func(p string) bool { _, err := fs.Stat(root, p); return !errors.Is(err, fs.ErrNotExist) }
	switch {
	case exists("run/wpa_supplicant/" + ifname), exists("var/run/wpa_supplicant/" + ifname):
		return "wpa_supplicant"
	case exists("run/netplan/wpa-" + ifname + ".conf"), exists("run/systemd/system/netplan-wpa-" + ifname + ".service"):
		return "netplan"
	case nmManaged(root, ifindex):
		return "NetworkManager"
	case netplanNames(root, ifname):
		return "netplan"
	}
	return ""
}

func nmManaged(root fs.FS, ifindex int) bool {
	if ifindex <= 0 {
		return false
	}
	b, err := fs.ReadFile(root, "run/NetworkManager/devices/"+strconv.Itoa(ifindex))
	if err != nil {
		return false // no file: NetworkManager does not run or does not know the device
	}
	return !bytes.Contains(b, []byte("managed=false"))
}

// netplanNames reports whether a netplan source names the interface in a wifis: block. It reads
// the text only: a line "wifis:" followed by an indented "<if>:" line.
func netplanNames(root fs.FS, ifname string) bool {
	files, err := fs.Glob(root, "etc/netplan/*.yaml")
	if err != nil {
		return true
	}
	for _, f := range files {
		b, err := fs.ReadFile(root, filepath.ToSlash(f))
		if err != nil {
			continue // root's 0600 file: netplan's generated marks in /run above stand for it
		}
		in := false
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			switch {
			case t == "wifis:":
				in = true
			case in && t == ifname+":":
				return true
			case in && t != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
				in = false
			}
		}
	}
	return false
}
