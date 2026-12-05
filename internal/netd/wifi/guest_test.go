//go:build !router

package wifi

import (
	"testing"
	"testing/fstest"
)

func radios(names ...string) fstest.MapFS {
	m := fstest.MapFS{"sys/class/net/eth0/address": {}}
	for _, n := range names {
		m["sys/class/net/"+n+"/wireless/x"] = &fstest.MapFile{}
	}
	return m
}

func TestLoadGuest(t *testing.T) {
	on := map[string]string{"enabled": "true", "ssid": "Guest", "password": "guestpass1"}
	cases := []struct {
		name   string
		guest  map[string]string
		uplink string
		sys    fstest.MapFS
		off    string
		iface  string
	}{
		{"disabled", map[string]string{}, "", radios("wlan0"), GuestOffDisabled, ""},
		{"detected", on, "", radios("wlan1", "wlan0"), "", "wlan0"},
		{"skips uplink radio", on, "wlan0", radios("wlan0", "wlan1"), "", "wlan1"},
		{"no radio", on, "", radios(), GuestOffNoRadio, ""},
		{"uplink radio named", map[string]string{"enabled": "true", "interface": "wlan0", "ssid": "G"}, "wlan0", radios("wlan0"), GuestOffInUse, ""},
	}
	for _, c := range cases {
		p, err := LoadGuest(c.guest, map[string]string{"wifi_country_code": "hu"}, c.uplink, c.sys)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.Off != c.off || p.Iface() != c.iface || p.Station.AP != nil {
			t.Errorf("%s: off %q iface %q", c.name, p.Off, p.Iface())
		}
		if c.iface != "" && (p.Metric != 600 || p.Station.Country != "HU" || !p.Station.Enabled) {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
}

func TestLoadGuestOpenDropsPass(t *testing.T) {
	p, err := LoadGuest(map[string]string{"enabled": "true", "ssid": "G", "password": "guestpass1", "security": "open", "metric": "700"},
		nil, "", radios("wlan0"))
	if err != nil || p.Station.Pass != "" || p.Metric != 700 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestLoadGuestRefusesBad(t *testing.T) {
	if _, err := LoadGuest(map[string]string{"metric": "0"}, nil, "", nil); err == nil {
		t.Fatal("metric 0 taken")
	}
	if _, err := LoadGuest(map[string]string{"password": "short"}, nil, "", nil); err == nil {
		t.Fatal("short passphrase taken")
	}
}

func TestGuestSecurityReachesNetwork(t *testing.T) {
	p, err := LoadGuest(map[string]string{"enabled": "true", "ssid": "G", "password": "guestpass1", "security": "wpa2"},
		nil, "", radios("wlan0"))
	if err != nil || p.Station.network().Sec != "wpa2" || p.Network(Network{SSID: "X"}).Sec != "wpa2" {
		t.Fatalf("%+v %v", p, err)
	}
	q := p.WithNetwork(Network{SSID: "Cafe", Pass: "cafepass1"})
	if q.Station.Sec != "wpa2" || q.Station.SSID != "Cafe" || q.Station.Sum == p.Station.Sum {
		t.Fatalf("%+v", q.Station)
	}
}
