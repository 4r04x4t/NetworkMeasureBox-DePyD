package netx

import (
	"errors"
	"strings"
	"testing"
)

const route4 = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
br-lan	0001A8C0	00000000	0001	0	0	0	00FFFFFF	0	0	0
wwan0	00000000	0101A8C0	0003	0	0	20	00000000	0	0	0
eth0.2	00000000	01000A0A	0003	0	0	10	00000000	0	0	0
usb0	00000000	01000A0A	0003	0	0	10	00000000	0	0	0
down0	00000000	01000A0A	0002	0	0	1	00000000	0	0	0
rej0	00000000	01000A0A	0201	0	0	0	00000000	0	0	0
`

const route6 = `fd000000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 br-lan
00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 wwan0
00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000200 00000001 00000000 00000003 eth0.2
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 00000001 00000001 00000000 00000201 rej0
`

// SPD1-R9: the default route of each family is the up route to 0/0 with the lowest metric (the
// first line on a tie); routes that are down or reject, lo's unreachable route and other
// destinations are not; a table without one is ErrNoRoute.
func TestDefaultRoutes(t *testing.T) {
	dir := t.TempDir()
	src := Sources{Route: writeFile(t, dir, "route", route4), Route6: writeFile(t, dir, "ipv6_route", route6)}
	r4, err := DefaultRoute4(src)
	if err != nil || r4 != (Route{Link: "eth0.2", Metric: 10}) {
		t.Fatalf("IPv4: %+v %v", r4, err)
	}
	r6, err := DefaultRoute6(src)
	if err != nil || r6 != (Route{Link: "eth0.2", Metric: 0x200}) {
		t.Fatalf("IPv6: %+v %v", r6, err)
	}
	for _, text := range []string{"", "Iface\tDestination\n", "Iface x\nbr-lan\t0001A8C0\t0\t0001\t0\t0\t0\t00FFFFFF\n",
		"Iface x\nbad/name\t00000000\t0\t0003\t0\t0\t0\t00000000\n", "Iface x\neth0\t00000000\t0\t0003\t0\t0\t-1\t00000000\n"} {
		if _, err := DefaultRoute4Of([]byte(text)); !errors.Is(err, ErrNoRoute) {
			t.Errorf("%q: %v, want ErrNoRoute", text, err)
		}
	}
	// The header line is never a route, whatever it says.
	if _, err := DefaultRoute4Of([]byte("eth0\t00000000\t0\t0003\t0\t0\t0\t00000000\n")); !errors.Is(err, ErrNoRoute) {
		t.Errorf("a first line was read as a route: %v", err)
	}
	if _, err := DefaultRoute6Of([]byte(lastLines(route6, 2))); !errors.Is(err, ErrNoRoute) {
		t.Errorf("lo and reject only: %v", err)
	}
	if _, err := DefaultRoute4(Sources{Route: dir + "/missing"}); err == nil || errors.Is(err, ErrNoRoute) {
		t.Errorf("a missing file: %v", err)
	}
}

func FuzzRoutes(f *testing.F) {
	f.Add([]byte(route4))
	f.Add([]byte(route6))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, fn := range []func([]byte) (Route, error){DefaultRoute4Of, DefaultRoute6Of} {
			r, err := fn(data)
			if err == nil && (!ValidLink(r.Link) || r.Link == "") {
				t.Fatalf("route over a bad link %q", r.Link)
			}
		}
	})
}

// lastLines is the last n lines of text.
func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	return strings.Join(lines[len(lines)-n:], "\n") + "\n"
}
