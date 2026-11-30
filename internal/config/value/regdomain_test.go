package value

import (
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

// TestPFRulesElements: each element of json:pf_rules is checked by F-04a's grammar; a failing
// element is left out with one type issue, the others are kept in canonical member order
// (O-F04-160).
func TestPFRulesElements(t *testing.T) {
	good := `{"name":"web","proto":"tcp","ext":"8080","ip":"192.0.2.20","port":80,"on":true}`
	bad := []string{
		`{"name":"bad!","proto":"tcp","ext":"1","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"` + strings.Repeat("a", 33) + `","proto":"tcp","ext":"1","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"x","proto":"icmp","ext":"1","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"x","proto":"udp","ext":"0","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"x","proto":"udp","ext":"1-1001","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"x","proto":"udp","ext":"+5","ip":"192.0.2.21","port":1,"on":true}`,
		`{"name":"x","proto":"both","ext":"5","ip":"2001:db8::1","port":1,"on":true}`,
		`{"name":"x","proto":"both","ext":"5","ip":"192.0.2.21","port":70000,"on":true}`,
		`{"name":"x","proto":"both","ext":"5","ip":"192.0.2.21","port":1,"on":true,"extra":1}`,
	}
	for _, b := range bad {
		r := checkPFRules(schema.Key{}, "["+good+","+b+"]")
		if !r.OK || r.Text != "["+good+"]" || len(r.Problems) != 1 || r.Problems[0].Code != CodeType {
			t.Errorf("%s: %+v", b, r)
		}
	}
	if r := checkPFRules(schema.Key{}, `[{"on":true,"port":80,"ip":"192.0.2.20","ext":"8080","proto":"tcp","name":"web"}]`); r.Text != "["+good+"]" || len(r.Problems) != 0 {
		t.Fatalf("canonical order: %+v", r)
	}
	if r := checkPFRules(schema.Key{}, "["+strings.Repeat(good+",", 64)+good+"]"); r.OK {
		t.Fatal("65 rules accepted")
	}
}

// TestWifiCountryKnown: "00" and an assigned code pass (upper-cased); a user-assigned code is
// not_allowed (REQ-CL-0027).
func TestWifiCountryKnown(t *testing.T) {
	for in, want := range map[string]string{"de": "DE", "00": "00", "US": "US"} {
		if got, code := wifiCountry(in); got != want || code != "" {
			t.Errorf("%s: %s %s", in, got, code)
		}
	}
	for _, in := range []string{"ZZ", "XA", "AA", "QM"} {
		if _, code := wifiCountry(in); code != CodeNotAllowed {
			t.Errorf("%s: %s", in, code)
		}
	}
}
