//go:build !router

package fulld

import (
	"errors"
	"net/netip"
	"testing"

	"nmb/internal/export"

	"nmb/netd/link"
	"nmb/platform/linux/rtnl"
)

// SETUPCOL: netd's mode words map to the row codes; no netd socket is standalone.
func TestSetupModeCodes(t *testing.T) {
	for in, want := range map[string]string{link.ModeStandalone: "standalone", link.ModeRouter: "mode_a",
		link.ModeBridge: "mode_b", "switching": ""} {
		if got := modeCode(in); got != want {
			t.Errorf("modeCode(%q) = %q, want %q", in, got, want)
		}
	}
}

// SETUPCOL: the default route's link, its kind and its ISP path as Python's net_setup gives them.
func TestSetupReaderReadsLink(t *testing.T) {
	snap := &rtnl.Snapshot{
		Links: map[int32]rtnl.Link{2: {Index: 2, Name: "eth0", ARPType: 1}, 3: {Index: 3, Name: "ppp0", Kind: "ppp", ARPType: 512},
			4: {Index: 4, Name: "br-pass", Kind: "bridge", ARPType: 1}},
		Addrs: []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.168.1.5/24")},
			{Link: 3, Prefix: netip.MustParsePrefix("100.70.1.2/32")}},
		Routes: []rtnl.Route{{Family: 2, Dst: netip.MustParsePrefix("0.0.0.0/0"), Link: 2, Metric: 100}},
	}
	s := setupReader{mode: func() string { return "mode_b" }, snap: func() (*rtnl.Snapshot, error) { return snap, nil },
		classify: link.Classify}
	cases := map[string]struct{ kind, path string }{"": {"ethernet", "behind_router"}, "ppp0": {"pppoe", "direct_pppoe"},
		"br-pass": {"passthrough", ""}, "gone0": {"", ""}}
	for name, w := range cases {
		got := s.read(name)
		if got.BoxMode != "mode_b" || got.UplinkKind != w.kind || got.ISPPath != w.path {
			t.Errorf("read(%q) = %+v, want %+v", name, got, w)
		}
	}
	s.snap = func() (*rtnl.Snapshot, error) { return nil, errors.New("no netlink") }
	if got := s.read(""); got.BoxMode != "mode_b" || got.UplinkKind != "" {
		t.Errorf("read without links = %+v", got)
	}
}

// SETUPCOL: isp_path from the link's own address.
func TestSetupISPPath(t *testing.T) {
	for a, want := range map[string]string{"100.64.0.1": "direct_cgnat", "10.0.0.2": "behind_router", "81.2.3.4": "direct_public"} {
		if got := ispPath("ethernet", netip.MustParseAddr(a)); got != want {
			t.Errorf("ispPath(%s) = %q, want %q", a, got, want)
		}
	}
}

// SETUPCOL: the zone's name from TZ, the /etc/localtime link, /etc/timezone; a bad one is unnamed.
func TestSystemZoneName(t *testing.T) {
	noFile := func(string) ([]byte, error) { return nil, errors.New("none") }
	noLink := func(string) (string, error) { return "", errors.New("none") }
	env := func(v string) func(string) string { return func(string) string { return v } }
	link := func(string) (string, error) { return "../usr/share/zoneinfo/Europe/Budapest", nil }
	file := func(string) ([]byte, error) { return []byte("Europe/Vienna\n"), nil }
	for want, z := range map[string]export.Zone{
		"Europe/Paris":    systemZone(env(":Europe/Paris"), link, file),
		"Europe/Budapest": systemZone(env(""), link, file),
		"Europe/Vienna":   systemZone(env(""), noLink, file),
		"":                systemZone(env("../x"), noLink, noFile),
	} {
		if z.Name != want || z.Loc == nil {
			t.Errorf("zone %+v, want %q", z, want)
		}
	}
}
