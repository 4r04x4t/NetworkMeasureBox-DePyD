package speedconf

import "testing"

// TestWebMixedEngines (package RTUI2): the page's engine switches set speedtest.mixed_engines,
// the key nmbd reads for a person's test. The page's value is refused whole on a word the schema
// does not have, a word twice, an empty list or any space; a taken value reads back from the
// override and is applied over root's file.
func TestWebMixedEngines(t *testing.T) {
	tb := NewWebTable(routerLimits())
	for text, want := range map[string]string{
		"iperf3,librespeed,cloudflare": "", "fastcom": "", "cloudflare,fastcom,iperf3": "",
		"": "enum", "iperf3,iperf3": "enum", "iperf3, cloudflare": "enum", "netflix": "enum", "IPERF3": "enum", "iperf3,": "enum",
	} {
		canon, code := tb.Check("mixed_engines", text)
		if code != want || (code == "" && canon != text) {
			t.Errorf("%q: %q %q, want code %q", text, canon, code, want)
		}
	}
	src := confDir(t, webOn+"actions = all\n[speedtest]\nmixed_engines = cloudflare,iperf3\n")
	ov := Overlay{Read: func() ([]byte, error) { return []byte("[speedtest]\nmixed_engines = iperf3,fastcom\n"), nil }, Limits: routerLimits()}
	s := ReadMerged(src, ov)
	if got := s.Speedtest.MixedEngines; len(got) != 2 || got[0] != "iperf3" || got[1] != "fastcom" || s.Override.State != OverrideApplied {
		t.Fatalf("merged %v state %s code %s", got, s.Override.State, s.Override.Code)
	}
	v := tb.View(&s)
	if m := v[webMixed]; m.Field != "mixed_engines" || m.Value != "iperf3,fastcom" || m.Source != SourceWeb || len(m.Options) != 6 {
		t.Fatalf("view %+v", m)
	}
	if s.Override.File>>webMixed&1 == 0 {
		t.Fatal("root's mixed_engines not marked as the file's")
	}
}
