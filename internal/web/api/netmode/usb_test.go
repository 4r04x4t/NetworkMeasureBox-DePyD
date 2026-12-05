//go:build !router

package netmode_test

import (
	"strings"
	"testing"

	area "nmb/internal/web/api/netmode"
	"nmb/internal/web/server"
)

// USBUP-7: the USB uplink routes are the owner's with CSRF; save and disconnect need the
// password and go as one timed change of usb_uplink.*, audited; bad values are refused before
// nmb-netd is asked.
func TestUSBRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/usb-uplink/status", "", false); w.Code != 401 && w.Code != 403 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	b.signIn()
	save := `{"current_password":"` + password + `","enabled":"true","priority":"preferred","interface":"enx1"}`
	if w := b.do("POST", "/api/usb-uplink/save", save, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"current_password":"wrong","enabled":"true"}`, `{"current_password":"x","priority":"first"}`,
		`{"current_password":"x","interface":"../a"}`, `{"current_password":"x","enabled":"yes"}`} {
		if w := b.do("POST", "/api/usb-uplink/save", bad, true); w.Code < 400 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if len(b.nets) != 0 {
		t.Fatalf("a refused save reached nmb-netd: %+v", b.nets)
	}
	checkUSBSaveDisconnect(t, b, save)
	b.nreply = area.NetReply{Values: map[string]string{"usb_uplink.enabled": "true", "gateway_ip": "10.0.0.1"}}
	w := b.do("GET", "/api/usb-uplink/status", "", false)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"part":"usb_uplink"`) || !strings.Contains(body, `"enabled":"true"`) || strings.Contains(body, "gateway_ip") {
		t.Fatalf("status: %d %s", w.Code, body)
	}
}

// checkUSBSaveDisconnect: save sends the three usb_uplink values, disconnect only enabled=false,
// audited.
func checkUSBSaveDisconnect(t *testing.T, b *bed, save string) {
	t.Helper()
	b.nreply = area.NetReply{Applied: true, ConfirmBy: 9}
	w := b.do("POST", "/api/usb-uplink/save", save, true)
	q := b.nets[len(b.nets)-1]
	if w.Code != 200 || q.Op != "set" || len(q.Values) != 3 || q.Values["usb_uplink.priority"] != "preferred" || q.Values["usb_uplink.interface"] != "enx1" {
		t.Fatalf("save: %d %s %+v", w.Code, w.Body, q)
	}
	w = b.do("POST", "/api/usb-uplink/disconnect", `{"current_password":"`+password+`"}`, true)
	q = b.nets[len(b.nets)-1]
	if w.Code != 200 || len(q.Values) != 1 || q.Values["usb_uplink.enabled"] != "false" || !strings.Contains(b.audits[len(b.audits)-1], area.RouteUSBDisconnect) {
		t.Fatalf("disconnect: %d %s %+v %v", w.Code, w.Body, q, b.audits)
	}
}

// USBUP-11: the Wi-Fi share routes: owner with CSRF and the password; a bad value is refused
// before nmb-netd; save sends wifi_share.* as one timed change; status shows netd's part.
func TestShareRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.do("POST", "/api/wifi-share/save", `{}`, false); w.Code != 401 && w.Code != 403 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	b.signIn()
	save := `{"current_password":"` + password + `","enabled":"true","lan_interface":"eth0","address":"192.168.80.1/24"}`
	if w := b.do("POST", "/api/wifi-share/save", save, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	checkShareRefused(t, b)
	b.nreply = area.NetReply{Applied: true}
	w := b.do("POST", "/api/wifi-share/save", save, true)
	q := b.nets[len(b.nets)-1]
	if w.Code != 200 || q.Op != "set" || q.Values["wifi_share.enabled"] != "true" || q.Values["wifi_share.lan_interface"] != "eth0" || q.Values["wifi_share.address"] != "192.168.80.1/24" || !strings.Contains(b.audits[len(b.audits)-1], area.RouteShareSave) {
		t.Fatalf("save: %d %s %+v", w.Code, w.Body, q)
	}
	if w := b.do("GET", "/api/wifi-share/status", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"part":"wifi_share"`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
}

// checkShareRefused: bad values, a badly formed address and an empty change are refused before
// nmb-netd is asked.
func checkShareRefused(t *testing.T, b *bed) {
	t.Helper()
	for _, bad := range []string{`{"current_password":"wrong","enabled":"true"}`, `{"current_password":"x","lan_interface":"a b"}`, `{"current_password":"x","address":"10.0.0.1/8"}`} {
		if w := b.do("POST", "/api/wifi-share/save", bad, true); w.Code < 400 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	for _, addr := range []string{"x", "fd00::1/64", "192.168.80.1", "192.168.080.1/24"} { // the address's form
		if w := b.do("POST", "/api/wifi-share/save", `{"current_password":"`+password+`","address":"`+addr+`"}`, true); w.Code != 400 || len(b.nets) != 0 {
			t.Fatalf("address %s: %d %+v", addr, w.Code, b.nets)
		}
	}
	if w := b.do("POST", "/api/wifi-share/save", `{"current_password":"`+password+`"}`, true); errCode(w) != server.CodeMissingField || len(b.nets) != 0 {
		t.Fatalf("nothing to change: %d %+v", w.Code, b.nets)
	}
}
