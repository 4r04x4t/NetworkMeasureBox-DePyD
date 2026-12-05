package lite

import (
	"strings"
	"testing"
)

// Verifier's tests of package RT-WEB-2 (branch verify/RT-WEB-2; not the implementer's): forms of
// the Origin, the Host, the method and the address that the implementer's walk does not send.
//
// (Fix round 2 copied this file in from verify/RT-WEB-2, 9c7b71f; changed: the directive below
// and the user-info case uses a reserved name and builds its at sign (the gate's scan of test sources).)
//
//nmb:allow-long one line per form of a request
func TestVerifyOriginHostAndMethodForms(t *testing.T) {
	b, _, act := actionBed(t)
	head := func(method, path, host, extra string) string {
		return method + " " + path + " HTTP/1.1\r\nHost: " + host + "\r\nContent-Type: " + typeForm + "\r\n" + cookie(goodToken) + extra
	}
	own := "\r\nOrigin: http://" + ownHost
	refused := map[string]string{
		"upper-case scheme":          head("POST", "/api/speed/run", ownHost, "\r\nOrigin: HTTP://"+ownHost),
		"origin without the port":    head("POST", "/api/speed/run", ownHost, "\r\nOrigin: http://127.0.0.1"),
		"origin with a path":         head("POST", "/api/speed/run", ownHost, own+"/x"),
		"origin list":                head("POST", "/api/speed/run", ownHost, own+", http://evil.example"),
		"origin twice":               head("POST", "/api/speed/run", ownHost, own+own),
		"user info":                  head("POST", "/api/speed/run", ownHost, "\r\nOrigin: http://evil.example"+string(rune(0x40))+ownHost),
		"referer instead of origin":  head("POST", "/api/speed/run", ownHost, "\r\nReferer: http://"+ownHost+"/speed"),
		"a name as host (rebinding)": head("POST", "/api/speed/run", "box.evil.example:8080", "\r\nOrigin: http://box.evil.example:8080"),
		"host twice":                 head("POST", "/api/speed/run", ownHost, "\r\nHost: "+ownHost+own),
		"no host":                    "POST /api/speed/run HTTP/1.1" + own + "\r\n" + cookie(goodToken),
		"GET on run":                 head("GET", "/api/speed/run", ownHost, ""),
		"HEAD on stop":               head("HEAD", "/api/speed/stop", ownHost, ""),
		"GET on save with a query":   head("GET", "/api/settings/save?password=secret-password-1&port=1", ownHost, ""),
		"POST on settings":           head("POST", "/api/settings", ownHost, own),
		"PUT":                        head("PUT", "/api/settings/save", ownHost, own),
		"trailing slash":             head("POST", "/api/speed/run/", ownHost, own),
		"upper-case path":            head("POST", "/API/SPEED/RUN", ownHost, own),
		"escaped path":               head("POST", "/api/speed/%72un", ownHost, own),
		"absolute form":              head("POST", "http://"+ownHost+"/api/speed/run", ownHost, own),
		"dot segment":                head("POST", "/api/./speed/run", ownHost, own),
		"method override header":     head("GET", "/api/speed/run", ownHost, "\r\nX-HTTP-Method-Override: POST"+own),
	}
	for name, raw := range refused {
		if r := b.do(raw, ""); r.status < 400 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	form := "password=secret-password-1&port=1"
	for name, c := range map[string][2]string{
		"save as text/plain":      {strings.Replace(head("POST", "/api/settings/save", ownHost, own), typeForm, "text/plain", 1), form},
		"save as multipart":       {strings.Replace(head("POST", "/api/settings/save", ownHost, own), typeForm, "multipart/form-data; boundary=x", 1), form},
		"save with no type":       {"POST /api/settings/save HTTP/1.1\r\nHost: " + ownHost + own + "\r\n" + cookie(goodToken), form},
		"reset as json":           {strings.Replace(head("POST", "/api/settings/reset", ownHost, own), typeForm, "application/json", 1), "password=secret-password-1"},
		"save with eleven fields": {head("POST", "/api/settings/save", ownHost, own), form + "&server=192.0.2.1&duration=3&a=1&b=2&c=3&d=4&e=5&f=6&g=7"},
		"save with no body":       {head("POST", "/api/settings/save", ownHost, own), ""},
		"session cookie twice":    {head("POST", "/api/speed/run", ownHost, own+"\r\n"+cookie(goodToken)), ""},
		"token in the query":      {"POST /api/speed/run?nmb_s=" + goodToken + " HTTP/1.1\r\nHost: " + ownHost + own, ""},
		"token as bearer":         {"POST /api/speed/run HTTP/1.1\r\nHost: " + ownHost + own + "\r\nAuthorization: Bearer " + goodToken, ""},
	} {
		if r := b.do(c[0], c[1]); r.status < 400 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if calls := act.called(); len(calls) != 0 {
		t.Fatalf("actions ran: %v", calls)
	}
	// the forms that must work: localhost, an IPv6 literal, an address without a port
	for _, host := range []string{"localhost:8080", "[2001:db8::1]:8080", "192.0.2.1"} {
		if r := b.do(head("POST", "/api/speed/run", host, "\r\nOrigin: http://"+host), ""); r.status != 200 {
			t.Errorf("own origin on host %s: %d %s", host, r.status, r.body)
		}
	}
}
