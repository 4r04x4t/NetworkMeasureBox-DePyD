//go:build !router

package fulld

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/netd/link"
	"nmb/platform/linux/rtnl"
)

// The measuring uplink of the speed tests (package G5c; Python's [network] measurement_link and
// measurement_interface): read at every run from root's nmb.conf with the box settings file over
// it (the settings page writes measurement_link there), chosen by netd/link.MeasuringLink on a
// fresh read of the kernel's links (reads need no capability), and the engines' sockets pinned
// to it with SO_BINDTODEVICE. Nothing here changes a link or a route.

// The [network] keys the choice reads.
const (
	keyMeasureLink  = "network.measurement_link"
	keyMeasureIface = "network.measurement_interface"
	keyWAN          = "network.wan_interface"
	keyWAN2         = "network.wan2_interface"
)

// Words of measurement_interface that name no link.
const (
	ifaceWAN  = "wan"
	ifaceWAN2 = "wan2"
	ifaceAll  = "all"
)

// uplinkConf chooses runner.Uplink.
type uplinkConf struct {
	src   speedconf.Source
	box   boxConf
	keys  *schema.Table
	snap  func() (*rtnl.Snapshot, error)
	facts func(link string) (budget.Facts, error)
}

// newUplinkConf is the daemon's chooser: the system's links and their sysfs facts.
func (p Places) newUplinkConf() uplinkConf {
	return uplinkConf{src: p.speedconfSource(), box: boxConf{p}, keys: schema.Load(), snap: readSnapshot,
		facts: runner.SysLinks{Src: netx.SystemSources()}.Facts}
}

// readSnapshot is one full read of the kernel's links, addresses and routes.
func readSnapshot() (*rtnl.Snapshot, error) {
	b, err := rtnl.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = b.Close() }()
	return b.Snapshot(context.Background())
}

// choose is the uplink of a run now, or runner.ErrNoUplink.
func (u uplinkConf) choose() (runner.Uplink, error) {
	s, err := u.snap()
	if err != nil {
		return runner.Uplink{}, fmt.Errorf("fulld: links: %w", err)
	}
	r := link.MeasuringLink(u.input(s))
	if r.State != link.StateOK {
		return runner.Uplink{}, runner.ErrNoUplink
	}
	return runner.Uplink{Link: r.Link, Src4: r.SourceV4, Src6: r.SourceV6}, nil
}

// input is MeasuringLink's input from the settings and the snapshot.
func (u uplinkConf) input(s *rtnl.Snapshot) link.Input {
	vals := u.values()
	in := link.Input{Snap: s, Class: u.classify, Pick: vals[keyMeasureLink], Mode: link.ModeStandalone,
		WAN: vals[keyWAN], WAN2: vals[keyWAN2]}
	switch mi := vals[keyMeasureIface]; mi {
	case ifaceWAN, ifaceAll, "":
	case ifaceWAN2:
		in.UseWAN2 = true
	default:
		in.Pin = mi
	}
	in.WiFi = u.firstOf(s, link.ClassWireless)
	in.USB = u.firstOf(s, link.ClassUSB)
	return in
}

// values are the checked [network] values: root's file, measurement_link of the box file over
// it; a value its row refuses is the row's default.
func (u uplinkConf) values() map[string]string {
	raw, _ := speedconf.SectionValues(u.src, "network", []string{"measurement_link", "measurement_interface",
		"wan_interface", "wan2_interface"})
	vals := map[string]string{}
	for k, v := range raw {
		vals["network."+k] = v
	}
	if v, ok := u.box.stored()[keyMeasureLink]; ok {
		vals[keyMeasureLink] = v
	}
	out := map[string]string{}
	for _, name := range []string{keyMeasureLink, keyMeasureIface, keyWAN, keyWAN2} {
		out[name] = u.checked(vals, name)
	}
	return out
}

// checked is the value of name when its row takes it, else the row's default.
func (u uplinkConf) checked(vals map[string]string, name string) string {
	k, ok := u.keys.Lookup(name)
	if !ok {
		return ""
	}
	if text, set := vals[name]; set {
		if r := value.Check(k, strings.TrimSpace(text)); r.OK {
			return r.Text
		}
	}
	def, _ := k.Effective()
	return def
}

// classify is the link's class: the sysfs facts name Wi-Fi and USB links, the kernel facts the
// rest (link.Classify cannot tell a Wi-Fi link from a wired one).
func (u uplinkConf) classify(l rtnl.Link) string {
	c := link.Classify(l)
	if c != link.ClassWired || u.facts == nil {
		return c
	}
	f, err := u.facts(l.Name)
	switch {
	case err != nil:
		return c
	case f.Class == budget.ClassWifi:
		return link.ClassWireless
	case f.Class == budget.ClassUSB:
		return link.ClassUSB
	}
	return c
}

// firstOf is the link of the class with a usable address, by ascending index ("": none).
func (u uplinkConf) firstOf(s *rtnl.Snapshot, class string) string {
	var idx []int32
	for i, l := range s.Links {
		if l.AdminUp() && u.classify(l) == class {
			idx = append(idx, i)
		}
	}
	sort.Slice(idx, func(a, b int) bool { return idx[a] < idx[b] })
	for _, i := range idx {
		_, ok4 := s.UsableAddr(i, 4)
		_, ok6 := s.UsableAddr(i, 6)
		if ok4 || ok6 {
			return s.Links[i].Name
		}
	}
	return ""
}

// pinDial is the engines' dialer pinned to the link.
func pinDial(name string) speed.DialFunc {
	return netx.Dialer{Link: name}.DialDirect
}
