package netx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Route flags of linux/route.h and linux/ipv6_route.h.
const (
	rtfUp     = 0x0001
	rtfReject = 0x0200
	// routeFileLimit bounds one routing table file (a router has a few dozen lines).
	routeFileLimit = 256 << 10
	loopbackLink   = "lo"
)

// ErrNoRoute is the answer for a table without a usable default route.
var ErrNoRoute = errors.New("netx: no default route")

// Route is the default route of one family: its link and metric.
type Route struct {
	Link   string
	Metric uint32
}

// DefaultRoute4 is the IPv4 default route of the table at src.Route (DefaultRoute4Of).
func DefaultRoute4(src Sources) (Route, error) {
	data, err := readLimited(src.Route, routeFileLimit)
	if err != nil {
		return Route{}, fmt.Errorf("netx: IPv4 routes: %w", err)
	}
	return DefaultRoute4Of(data)
}

// DefaultRoute6 is the IPv6 default route of the table at src.Route6 (DefaultRoute6Of).
func DefaultRoute6(src Sources) (Route, error) {
	data, err := readLimited(src.Route6, routeFileLimit)
	if err != nil {
		return Route{}, fmt.Errorf("netx: IPv6 routes: %w", err)
	}
	return DefaultRoute6Of(data)
}

// DefaultRoute4Of reads /proc/net/route text (a header line, then "Iface Destination Gateway
// Flags RefCnt Use Metric Mask MTU Window IRTT", hexadecimal in the kernel's byte order, so only
// the value 0 is compared): the route with destination and mask 0 and RTF_UP whose metric is
// lowest, the first such line on a tie. A line that does not parse is skipped; a table without
// such a route is ErrNoRoute.
func DefaultRoute4Of(data []byte) (Route, error) {
	var best Route
	found := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for first := true; sc.Scan(); first = false {
		f := strings.Fields(sc.Text())
		if first || len(f) < 8 || !ValidLink(f[0]) || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, err1 := strconv.ParseUint(f[3], 16, 32)
		metric, err2 := strconv.ParseUint(f[6], 10, 32)
		if err1 != nil || err2 != nil || flags&rtfUp == 0 || flags&rtfReject != 0 {
			continue
		}
		if !found || uint32(metric) < best.Metric {
			best, found = Route{Link: f[0], Metric: uint32(metric)}, true
		}
	}
	return pick(best, found, sc.Err())
}

// zero128 is the all-zero IPv6 address in the table's 32-digit form.
const zero128 = "00000000000000000000000000000000"

// DefaultRoute6Of reads /proc/net/ipv6_route text ("dest destlen src srclen nexthop metric refcnt
// use flags iface", hexadecimal, no header): the route ::/0 with RTF_UP and without RTF_REJECT,
// not on lo (the kernel's unreachable default lives there), whose metric is lowest.
func DefaultRoute6Of(data []byte) (Route, error) {
	var best Route
	found := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 10 || f[0] != zero128 || f[1] != "00" || !ValidLink(f[9]) || f[9] == loopbackLink {
			continue
		}
		metric, err1 := strconv.ParseUint(f[5], 16, 32)
		flags, err2 := strconv.ParseUint(f[8], 16, 32)
		if err1 != nil || err2 != nil || flags&rtfUp == 0 || flags&rtfReject != 0 {
			continue
		}
		if !found || uint32(metric) < best.Metric {
			best, found = Route{Link: f[9], Metric: uint32(metric)}, true
		}
	}
	return pick(best, found, sc.Err())
}

func pick(best Route, found bool, err error) (Route, error) {
	switch {
	case err != nil:
		return Route{}, fmt.Errorf("netx: routes: %w", err)
	case !found:
		return Route{}, ErrNoRoute
	}
	return best, nil
}
