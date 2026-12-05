package upnpwan

import (
	"net/netip"
	"testing"
)

const routeTable = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
	"eth0\t0002A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n" +
	"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"

func TestGateway(t *testing.T) {
	if a, ok := Gateway([]byte(routeTable)); !ok || a != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("%v %v", a, ok)
	}
	for name, tb := range map[string]string{
		"no gateway flag": "h\neth0\t00000000\t0101A8C0\t0001\t0\t0\t0\t00000000\n",
		"not default":     "h\neth0\t0002A8C0\t0101A8C0\t0003\t0\t0\t0\t00FFFFFF\n",
		"zero gateway":    "h\neth0\t00000000\t00000000\t0003\t0\t0\t0\t00000000\n",
		"bad hex":         "h\neth0\t00000000\tZZ01A8C0\t0003\t0\t0\t0\t00000000\n",
		"header only":     "eth0\t00000000\t0101A8C0\t0003\t0\t0\t0\t00000000\n",
	} {
		if a, ok := Gateway([]byte(tb)); ok {
			t.Errorf("%s: %v taken", name, a)
		}
	}
}

func FuzzGateway(f *testing.F) {
	f.Add([]byte(routeTable))
	f.Fuzz(func(t *testing.T, b []byte) {
		if a, ok := Gateway(b); ok && (!a.Is4() || a.IsUnspecified()) {
			t.Fatalf("%v taken", a)
		}
	})
}
