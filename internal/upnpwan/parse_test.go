package upnpwan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

var gw = netip.MustParseAddr("192.168.1.1")

const ssdpOK = "HTTP/1.1 200 OK\r\nST: " + Service + "\r\nLOCATION: http://192.168.1.1:5000/rootDesc.xml\r\n\r\n"

func TestLocation(t *testing.T) {
	u, err := Location([]byte(ssdpOK), gw)
	if err != nil || u.String() != "http://192.168.1.1:5000/rootDesc.xml" {
		t.Fatalf("%v %v", u, err)
	}
	for name, r := range map[string]string{
		"other host": strings.Replace(ssdpOK, "192.168.1.1:5000", "192.168.1.9:5000", 1),
		"https":      strings.Replace(ssdpOK, "http://", "https://", 1),
		"name":       strings.Replace(ssdpOK, "192.168.1.1", "router.example.test", 1),
		"user info":  strings.Replace(ssdpOK, "http://", "http://u:p@", 1),
		"other ST":   strings.Replace(ssdpOK, Service, "ssdp:all", 1),
		"not 200":    strings.Replace(ssdpOK, "200 OK", "404 Not Found", 1),
		"garbage":    "hello",
		"too large":  ssdpOK + strings.Repeat("X", MaxSSDP),
		"bad port":   strings.Replace(ssdpOK, ":5000", ":99999", 1),
	} {
		if _, err := Location([]byte(r), gw); err == nil {
			t.Errorf("%s taken", name)
		}
	}
}

const desc = `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><serviceList>
<service><serviceType>urn:schemas-upnp-org:service:Layer3Forwarding:1</serviceType><controlURL>/l3f</controlURL></service>
<service><serviceType>` + Service + `</serviceType><controlURL>/ctl/CmnIfCfg</controlURL></service>
</serviceList></device></root>`

func TestControlURL(t *testing.T) {
	loc, _ := url.Parse("http://192.168.1.1:5000/rootDesc.xml")
	u, err := ControlURL(loc, []byte(desc))
	if err != nil || u.String() != "http://192.168.1.1:5000/ctl/CmnIfCfg" {
		t.Fatalf("%v %v", u, err)
	}
	for name, d := range map[string]string{
		"other host": strings.Replace(desc, "/ctl/CmnIfCfg", "http://203.0.113.5/ctl", 1),
		"other port": strings.Replace(desc, "/ctl/CmnIfCfg", "http://192.168.1.1:81/ctl", 1),
		"no service": strings.Replace(desc, Service, "x", 1),
		"dtd":        `<!DOCTYPE r [<!ENTITY a "b">]>` + desc,
		"deep":       strings.Repeat("<a>", maxDepth+1) + strings.Repeat("</a>", maxDepth+1),
		"unclosed":   desc[:len(desc)-7],
		"too large":  desc + strings.Repeat(" ", MaxXML),
		"long text":  strings.Replace(desc, "/ctl/CmnIfCfg", strings.Repeat("a", maxText+1), 1),
	} {
		if _, err := ControlURL(loc, []byte(d)); err == nil {
			t.Errorf("%s taken", name)
		}
	}
}

func answer(field, v string) string {
	return `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
		`<u:R xmlns:u="` + Service + `"><` + field + `>` + v + `</` + field + `></u:R></s:Body></s:Envelope>`
}

func TestCounter(t *testing.T) {
	if v, err := Counter([]byte(answer("NewTotalBytesReceived", " 18446744073709551615 ")), "GetTotalBytesReceived"); err != nil || v != 1<<64-1 {
		t.Fatalf("%d %v", v, err)
	}
	for name, b := range map[string]string{
		"other counter": answer("NewTotalBytesSent", "5"),
		"negative":      answer("NewTotalBytesReceived", "-5"),
		"overflow":      answer("NewTotalBytesReceived", "18446744073709551616"),
		"empty":         answer("NewTotalBytesReceived", ""),
	} {
		if _, err := Counter([]byte(b), "GetTotalBytesReceived"); err == nil {
			t.Errorf("%s taken", name)
		}
	}
}

// Counters makes the two SOAP reads and refuses a redirect or an oversized answer.
func TestCounters(t *testing.T) {
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		act := r.Header.Get("SOAPAction")
		switch {
		case mode == "redirect":
			http.Redirect(w, r, "http://203.0.113.5/", http.StatusFound)
		case mode == "big":
			_, _ = w.Write([]byte(strings.Repeat("x", MaxXML+1)))
		case r.Method != http.MethodPost || !strings.HasPrefix(act, `"`+Service+"#"):
			http.Error(w, "no", http.StatusBadRequest)
		case strings.HasSuffix(act, `#GetTotalBytesReceived"`):
			_, _ = w.Write([]byte(answer("NewTotalBytesReceived", "100")))
		default:
			_, _ = w.Write([]byte(answer("NewTotalBytesSent", "7")))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL + "/ctl")
	rx, tx, err := Counters(context.Background(), u)
	if err != nil || rx != 100 || tx != 7 {
		t.Fatalf("%d %d %v", rx, tx, err)
	}
	for _, mode = range []string{"redirect", "big"} {
		if _, _, err := Counters(context.Background(), u); err == nil {
			t.Errorf("%s taken", mode)
		}
	}
}

func TestDiscoverRefusesNonLAN(t *testing.T) {
	for _, a := range []string{"203.0.113.1", "8.8.8.8", "::1"} {
		if _, err := Discover(context.Background(), netip.MustParseAddr(a)); err != ErrRefused {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func FuzzLocation(f *testing.F) {
	f.Add([]byte(ssdpOK))
	f.Fuzz(func(t *testing.T, b []byte) {
		if u, err := Location(b, gw); err == nil && (u.Scheme != "http" || u.Hostname() != "192.168.1.1") {
			t.Fatalf("%v taken", u)
		}
	})
}

func FuzzControlURL(f *testing.F) {
	f.Add([]byte(desc))
	loc, _ := url.Parse("http://192.168.1.1:5000/rootDesc.xml")
	f.Fuzz(func(t *testing.T, b []byte) {
		if u, err := ControlURL(loc, b); err == nil && u.Host != loc.Host {
			t.Fatalf("%v taken", u)
		}
	})
}

func FuzzCounter(f *testing.F) {
	f.Add([]byte(answer("NewTotalBytesSent", "7")))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = Counter(b, "GetTotalBytesSent") })
}
