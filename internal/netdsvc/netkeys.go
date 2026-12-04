//go:build !router

package netdsvc

import (
	"fmt"
	"strings"

	"nmb/internal/config/speedconf"
)

// rootValues reads keys from root's file: a plain key is of [network], a key "section.key" of
// its own section (package USBUP: [usb_uplink], [wifi_share]); the answer keeps the names asked.
func rootValues(root speedconf.Source, keys []string) (map[string]string, error) {
	bySection := map[string][]string{}
	for _, k := range keys {
		sec, short := splitKey(k)
		bySection[sec] = append(bySection[sec], short)
	}
	out := map[string]string{}
	for sec, shorts := range bySection {
		raw, code := speedconf.SectionValues(root, sec, shorts)
		if code != "" {
			return nil, fmt.Errorf("settings: %s", code)
		}
		for short, v := range raw {
			out[joinKey(sec, short)] = v
		}
	}
	return out, nil
}

// splitKey is a web key's section and key: "usb_uplink.enabled" or "gateway_ip" ([network]).
func splitKey(k string) (section, key string) {
	if sec, short, ok := strings.Cut(k, "."); ok {
		return sec, short
	}
	return "network", k
}

func joinKey(section, key string) string {
	if section == "network" {
		return key
	}
	return section + "." + key
}
