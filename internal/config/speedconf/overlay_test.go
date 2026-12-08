package speedconf

import (
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"nmb/internal/statefile"
)

// Package RT-WEB-2: root's switch [web] actions, the table of the eight keys the web page may
// set, and the page's override read over root's file (brief D1-D3).

// routerLimits are the router engine's limits (iperf3.RouterLimits: 4 streams, 15 s), no resolver.
func routerLimits() WebLimits { return WebLimits{MaxDuration: 15, MaxStreams: 4, Engines: true} }

const webOn = "[web]\nenabled = true\n"

// overlayOf is an overlay whose file holds text.
func overlayOf(text string) Overlay {
	return Overlay{Limits: routerLimits(), Read: func() ([]byte, error) { return []byte(text), nil }}
}

func missingErr() error { return &statefile.Error{Op: "read", Reason: statefile.ReasonMissing} }

// TestBadActionsValueIsOff (RTWEB2-R11, brief D1, Q1): the three words, in any case; no key is
// all (the brief's default for Q1) only while the page is on; any other word, a continued value
// and an unreadable file are off, and a bad word says so.
func TestBadActionsValueIsOff(t *testing.T) {
	if got := strings.Join(ActionWords(), ","); got != "off,test,all" {
		t.Fatalf("the words of [web] actions: %s", got)
	}
	for _, c := range []struct {
		name, text, want string
		bad              bool
	}{
		{"no file", "", ActionsOff, false},
		{"page off, no key", "[iperf]\nenabled = yes\n", ActionsOff, false},
		{"page off, actions all", "[web]\nactions = all\n", ActionsOff, false},
		{"page on, no key: Q1", webOn, ActionsAll, false},
		{"all", webOn + "actions = all\n", ActionsAll, false},
		{"test", webOn + "actions = Test\n", ActionsTest, false},
		{"off", webOn + "actions = off\n", ActionsOff, false},
		{"a bool word is not one of the three", webOn + "actions = true\n", ActionsOff, true},
		{"empty", webOn + "actions =\n", ActionsOff, true},
		{"two words", webOn + "actions = test all\n", ActionsOff, true},
		{"continued", webOn + "actions = all\n  more\n", ActionsOff, true},
		{"the last counts", webOn + "actions = all\nactions = off\n", ActionsOff, false},
		{"upper case", webOn + "actions = ALL\n", ActionsAll, false},
		// a letter that only folds to an ASCII one is not that letter: the word is bad, and says so
		{"a long s", webOn + "actions = te\u017ft\n", ActionsOff, true},
		{"a Kelvin sign in a word", webOn + "actions = \u212a\n", ActionsOff, true},
		{"[Web] is another section", "[Web]\nenabled = true\nactions = all\n", ActionsOff, false},
	} {
		s := Read(confDir(t, c.text))
		if s.Web.Actions != c.want || s.Web.ActionsBad != c.bad || c.bad != hasIssue(s.Issues, "actions", string(codeEnum)) {
			t.Errorf("%s: actions %q bad %v issues %v", c.name, s.Web.Actions, s.Web.ActionsBad, s.Issues)
		}
	}
	src := confDir(t, "")
	writeConf(t, src.Folder, webOn+"actions = all\n", 0o666) // writable by others: unreadable
	if s := Read(src); s.Web.Actions != ActionsOff {
		t.Errorf("unreadable file: actions %q", s.Web.Actions)
	}
}

// TestWebKeysAreSchemaRows (RTWEB2-R7): every row of the web's table is bound to its generated
// schema row, there are exactly the eight of brief D3, and the web's range is never wider than
// the schema's.
func TestWebKeysAreSchemaRows(t *testing.T) {
	tb := NewWebTable(routerLimits())
	want := "server,port,duration,streams,direction,schedule,interval,daily_cap,mixed_engines"
	if got := strings.Join(tb.Fields(), ","); got != want || len(tb.rows) != webCount {
		t.Fatalf("fields %s", got)
	}
	full := table(t)
	for i, r := range tb.rows {
		k, ok := full.Lookup(r.name)
		for what, bad := range map[string]bool{
			"no schema row": !ok, "not at its place": webPlace(r.name) != i, "another section": k.Section != r.row.Section,
			"another key": k.Key != r.row.Key, "another type": k.Type != r.row.Type,
			"wider than the schema's minimum": r.hi > 0 && k.Min.Set && float64(r.lo) < k.Min.Value,
			"wider than the schema's maximum": r.hi > 0 && k.Max.Set && float64(r.hi) > k.Max.Value,
			"personal":                        tb.Personal(r.form) != (r.name == "iperf.target_host"),
		} {
			if bad {
				t.Errorf("%s: %s (web %v..%v, schema row %+v)", r.name, what, r.lo, r.hi, k)
			}
		}
	}
	if !tb.Personal("nothing") {
		t.Error("an unknown field is not treated as personal data")
	}
}

// TestCheckWebValue (RTWEB2-R7, attack 6; KF-0242): each value at both edges and one past them,
// refused and never clamped; the engine's limits narrow the schema's (duration 60, streams 16);
// a host is an IP literal that a test may be aimed at.
//
//nmb:allow-long one line per value
func TestCheckWebValue(t *testing.T) {
	tb := NewWebTable(routerLimits())
	for _, c := range []struct{ form, text, canon, code string }{
		{"port", "1", "1", ""}, {"port", "65535", "65535", ""}, {"port", "0", "", "range"}, {"port", "65536", "", "range"},
		{"port", "+5201", "5201", ""}, {"port", "5201 ", "", "type"}, {"port", "", "", "type"}, {"port", "0x50", "", "type"},
		{"duration", "3", "3", ""}, {"duration", "15", "15", ""}, {"duration", "2", "", "range"}, {"duration", "16", "", "range"},
		{"duration", "60", "", "range"}, {"duration", "-3", "", "range"}, {"duration", "1e1", "", "type"},
		{"streams", "1", "1", ""}, {"streams", "4", "4", ""}, {"streams", "0", "", "range"}, {"streams", "5", "", "range"}, {"streams", "16", "", "range"},
		{"direction", "both", "both", ""}, {"direction", "Download", "download", ""}, {"direction", "upload", "upload", ""},
		{"direction", "bidir", "", "enum"}, {"direction", "", "", "enum"},
		{"schedule", "true", "true", ""}, {"schedule", "off", "false", ""}, {"schedule", "maybe", "", "type"},
		{"interval", "15", "15", ""}, {"interval", "10080", "10080", ""}, {"interval", "14", "", "range"}, {"interval", "0", "", "range"},
		{"interval", "10081", "", "range"}, {"interval", "99999999999999999999", "", "range"},
		{"daily_cap", "0", "0", ""}, {"daily_cap", "1e8", "1e+08", ""}, {"daily_cap", "250.5", "250.5", ""}, {"daily_cap", "-1", "", "range"},
		{"daily_cap", "100000001", "", "range"}, {"daily_cap", "nan", "", "type"}, {"daily_cap", "inf", "", "type"},
		{"server", "192.0.2.7", "192.0.2.7", ""}, {"server", "2001:db8::1", "2001:db8::1", ""}, {"server", mapped("192.0.2.7"), "192.0.2.7", ""},
		{"server", addr4(10, 0, 0, 1), addr4(10, 0, 0, 1), ""},
		{"server", "speed.example.net", "", "name_not_resolved"}, {"server", "localhost", "", "name_not_resolved"},
		{"server", "127.0.0.1", "", "address_refused"}, {"server", "0.0.0.0", "", "address_refused"}, {"server", addr4(169, 254, 1, 1), "", "address_refused"},
		{"server", "::1", "", "address_refused"}, {"server", "::", "", "address_refused"}, {"server", addr6(0xfe, 0x80), "", "address_refused"},
		{"server", addr4(224, 0, 0, 1), "", "address_refused"}, {"server", addr6(0xff, 0x02), "", "address_refused"}, {"server", mapped("127.0.0.1"), "", "address_refused"},
		{"server", addr6(0xfe, 0x80) + "%eth0", "", "type"}, {"server", "192.0.2.7:5201", "", "type"}, {"server", "", "", "type"}, {"server", "-", "", "type"},
		{"server", "192.0.2.7\n[web]", "", "type"}, {"port", "5201\nenabled = true", "", "type"}, {"port", "52\x0001", "", "type"},
		{"web.enabled", "true", "", CodeUnknownField}, {"data_cap.wired_mb", "1", "", CodeUnknownField}, {"extra_servers", "192.0.2.1", "", CodeUnknownField},
		{"", "1", "", CodeUnknownField},
	} {
		if canon, code := tb.Check(c.form, c.text); canon != c.canon || code != c.code {
			t.Errorf("%s = %q: %q %q, want %q %q", c.form, c.text, canon, code, c.canon, c.code)
		}
	}
	wide := NewWebTable(WebLimits{MaxDuration: 60, MaxStreams: 16})
	if _, code := wide.Check("duration", "60"); code != "" {
		t.Errorf("duration 60 under an engine that takes it: %s", code)
	}
	if _, code := wide.Check("duration", "61"); code != "range" {
		t.Errorf("duration past the schema: %q", code)
	}
}

// TestNoNameIsAServerFromTheWeb (fix round 2, finding 13): no build takes a server name from the
// page: the limits have no switch for it (the two engine limits are all there is), and every
// name is refused, also the ones that name the box itself. A name could resolve to loopback or
// to another address at every test; an IP literal cannot.
func TestNoNameIsAServerFromTheWeb(t *testing.T) {
	if n := reflect.TypeOf(WebLimits{}).NumField(); n != 3 { // the two engine limits and Engines (RTUI2: the engine switches, no name)
		t.Fatalf("WebLimits has %d fields: a new one must not let names in without a check of the resolved address", n)
	}
	for _, lim := range []WebLimits{routerLimits(), {MaxDuration: 60, MaxStreams: 16}, {}} {
		tb := NewWebTable(lim)
		for _, name := range []string{"localhost", "LOCALHOST", "localhost.", "ip6-localhost", "localhost.localdomain", "speed.example.net",
			"Speed.Example.net", "box.lan", "a", "127.1", "0x7f.1", "2130706433", "017700000001", "0"} {
			if canon, code := tb.Check("server", name); canon != "" || code != string(codeNameNotResolved) {
				t.Errorf("%+v: the name %q: %q %q", lim, name, canon, code)
			}
			s := ReadMerged(confDir(t, rootConf), Overlay{Limits: lim, Read: func() ([]byte, error) { return []byte("[iperf]\ntarget_host = " + name + "\n"), nil }})
			if s.Override.State != OverrideRefused || s.Iperf.TargetHost == name {
				t.Errorf("%+v: an override that names %q: %+v, server %q", lim, name, s.Override, s.Iperf.TargetHost)
			}
		}
	}
}

// The addresses a test server must not be are built here, not written: the test sources hold
// only documentation addresses as literals (internal/testbed/reserved).
func addr4(a, b, c, d byte) string { return netip.AddrFrom4([4]byte{a, b, c, d}).String() }

// addr6 is the address with the two leading bytes and a host of 1 (fe80::1, ff02::1).
func addr6(hi, lo byte) string { return netip.AddrFrom16([16]byte{0: hi, 1: lo, 15: 1}).String() }

// mapped is the IPv4-mapped IPv6 form of an IPv4 address.
func mapped(v4 string) string { return netip.AddrFrom16(netip.MustParseAddr(v4).As16()).String() }

const rootConf = webOn + "[iperf]\ntarget_host = 192.0.2.10\nduration = 5\nextra_servers = 192.0.2.11:5201\n" +
	"[speedtest]\niperf3_interval_min = 120\nschedule_quiet = 01:00-05:00\n[data_cap]\ndecision_wired = cap\nwired_mb = 500\n"

// TestOverrideAppliesOverRootsValues (RTWEB2-R8, R10, brief D2): a key of the override replaces
// root's value of that key; every other key is root's, and the view names each value's source.
func TestOverrideAppliesOverRootsValues(t *testing.T) {
	src := confDir(t, rootConf)
	s := ReadMerged(src, overlayOf("[iperf]\ntarget_host = 192.0.2.99\nparallel = 2\n[speedtest]\niperf3_interval_min = 30\n"))
	for what, ok := range map[string]bool{
		"applied": s.Override.State == OverrideApplied && s.Override.Code == "", "the server": s.Iperf.TargetHost == "192.0.2.99",
		"the streams": s.Iperf.Parallel == 2, "the interval": s.Speedtest.Iperf3IntervalMin == 30, "root's duration": s.Iperf.Duration == 5,
		"root's extra servers": len(s.Iperf.ExtraServers) == 1, "root's cap": s.DataCap.WiredMB.Value == 500,
		"root's quiet window": s.Speedtest.ScheduleQuiet != (Window{}), "root's switch": s.Web.Enabled,
	} {
		if !ok {
			t.Errorf("%s: %+v %+v %+v", what, s.Override, s.Iperf, s.Speedtest)
		}
	}
	got := map[string]string{}
	for _, v := range NewWebTable(routerLimits()).View(&s) {
		got[v.Field] = v.Value + " " + v.Source
	}
	for field, want := range map[string]string{"server": "192.0.2.99 web", "streams": "2 web", "interval": "30 web", "duration": "5 file",
		"port": "5201 default", "direction": "both default", "schedule": "false default", "daily_cap": "0 default"} {
		if got[field] != want {
			t.Errorf("%s: %q, want %q", field, got[field], want)
		}
	}
	checkNoOverride(t, src)
}

// checkNoOverride: without the file or without the stick root's values hold and the state says
// which; a read without an overlay has no state.
func checkNoOverride(t *testing.T, src Source) {
	t.Helper()
	for name, ov := range map[string]Overlay{
		OverrideNone:    {Limits: routerLimits(), Read: func() ([]byte, error) { return nil, missingErr() }},
		OverrideNoStick: {Limits: routerLimits(), Read: func() ([]byte, error) { return nil, errors.Join(ErrNoStick, errors.New("not mounted")) }},
	} {
		s := ReadMerged(src, ov)
		if got := s.Override; got.State != name || got.Web != 0 {
			t.Errorf("%s: %+v", name, got)
		}
		if s.Iperf.TargetHost != "192.0.2.10" {
			t.Errorf("%s: host %s", name, s.Iperf.TargetHost)
		}
	}
	if s := Read(src); s.Override.State != "" {
		t.Errorf("a read without an overlay: %+v", s.Override)
	}
}

// TestActionsOffIgnoresOverride (RTWEB2-R11, attack 8): with the page off, with actions off or
// test, with a bad actions word or with root's file not read, the override is not read at all.
func TestActionsOffIgnoresOverride(t *testing.T) {
	for name, text := range map[string]string{"page off": "[iperf]\ntarget_host = 192.0.2.10\n", "off": webOn + "actions = off\n",
		"test": webOn + "actions = test\n", "bad word": webOn + "actions = everything\n", "no file": ""} {
		reads := 0
		ov := Overlay{Limits: routerLimits(), Read: func() ([]byte, error) { reads++; return []byte("[iperf]\nduration = 7\n"), nil }}
		s := ReadMerged(confDir(t, text), ov)
		if reads != 0 || s.Override.State != OverrideOff || s.Iperf.Duration != 10 || s.Override.Web != 0 {
			t.Errorf("%s: %d reads, override %+v, duration %d", name, reads, s.Override, s.Iperf.Duration)
		}
	}
}

// TestBadOverrideIsIgnoredWhole (RTWEB2-R12, attack 7): an override with one thing wrong is not
// applied at all, root's values hold, and the state says refused with a code. (A link, a folder,
// a second link and a size over the limit are refused by the file read: internal/routerd
// TestOverrideOnlyOnTheMountedStick.)
func TestBadOverrideIsIgnoredWhole(t *testing.T) {
	good := "[iperf]\nduration = 7\n"
	for name, c := range map[string]struct{ text, code string }{
		"a key of [web]":            {good + "[web]\nenabled = true\n", CodeUnknownKey},
		"actions":                   {good + "[web]\nactions = all\n", CodeUnknownKey},
		"a cap key":                 {good + "[data_cap]\nwired_mb = 999999\n", CodeUnknownKey},
		"the metered decision":      {good + "[data_cap]\ndecision_usb = unlimited\n", CodeUnknownKey},
		"a key outside the list":    {good + "extra_servers = 192.0.2.66:5201\n", CodeUnknownKey},
		"bidir":                     {good + "bidir = true\n", CodeUnknownKey},
		"the quiet window":          {good + "[speedtest]\nschedule_quiet =\n", CodeUnknownKey},
		"an unknown key":            {good + "bogus = 1\n", CodeUnknownKey},
		"an unknown section":        {good + "[other]\nx = 1\n", CodeUnknownKey},
		"a value out of range":      {"[iperf]\nduration = 60\n", "range"},
		"a value of the wrong form": {"[iperf]\nduration = seven\n", "type"},
		"a name as the server":      {"[iperf]\ntarget_host = evil.example\n", "name_not_resolved"},
		"loopback as the server":    {"[iperf]\ntarget_host = 127.0.0.1\n", "address_refused"},
		"a continued line":          {"[iperf]\nduration = 7\n  8\n", CodeMultiline},
		"a key twice":               {good + "duration = 8\n", CodeDuplicateKey},
		"a line without a key":      {good + "what is this\n", CodeIgnoredLine},
		"a key before a section":    {"duration = 7\n" + good, CodeIgnoredLine},
		"not UTF-8":                 {good + "parallel = \xff\n", CodeEncoding},
		"[Iperf]":                   {"[Iperf]\nduration = 7\n", CodeSectionName},
		"a swallowed header":        {"[iperf]\nduration = 7\n  [speedtest]\n", CodeIgnoredLine},
		"1,025 bytes":               {good + "#" + strings.Repeat("x", MaxOverrideBytes-len(good)-1) + "\n", CodeOversized},
	} {
		s := ReadMerged(confDir(t, rootConf), overlayOf(c.text))
		if got := s.Override; got.State != OverrideRefused || got.Code != c.code || got.Web != 0 {
			t.Errorf("%s: override %+v, want refused %s", name, got, c.code)
		}
		rootHolds(t, name, s)
	}
	at := good + "#" + strings.Repeat("x", MaxOverrideBytes-len(good)-2) + "\n"
	if s := ReadMerged(confDir(t, rootConf), overlayOf(at)); len(at) != MaxOverrideBytes || s.Override.State != OverrideApplied || s.Iperf.Duration != 7 {
		t.Errorf("an override of %d bytes: %+v", len(at), s.Override)
	}
	for _, reason := range []statefile.Reason{statefile.ReasonNotRegular, statefile.ReasonOversized, statefile.ReasonWrongOwner, statefile.ReasonIO} {
		ov := Overlay{Limits: routerLimits(), Read: func() ([]byte, error) { return nil, &statefile.Error{Op: "read", Reason: reason} }}
		s := ReadMerged(confDir(t, rootConf), ov)
		if got := s.Override; got.State != OverrideRefused || got.Code != string(reason) {
			t.Errorf("a file refused as %s: %+v", reason, got)
		}
		rootHolds(t, string(reason), s)
	}
}

// rootHolds: the values of rootConf are the settings' (no part of an override was applied).
func rootHolds(t *testing.T, name string, s Settings) {
	t.Helper()
	for what, ok := range map[string]bool{"duration": s.Iperf.Duration == 5, "server": s.Iperf.TargetHost == "192.0.2.10", "bidir": !s.Iperf.Bidir,
		"cap": s.DataCap.WiredMB.Value == 500, "extra servers": len(s.Iperf.ExtraServers) == 1, "no web bit": s.Override.Web == 0} {
		if !ok {
			t.Errorf("%s: root's %s does not hold: %+v", name, what, s.Iperf)
		}
	}
}

// TestOverrideCannotSetWebOrCaps (RTWEB2-R11): whatever the override holds, [web] and the caps
// are root's: a planted override that asks for them changes nothing, and an applied one cannot
// carry them.
func TestOverrideCannotSetWebOrCaps(t *testing.T) {
	root := "[web]\nenabled = true\nactions = all\n[data_cap]\ndecision_usb = cap\nusb_mb = 100\n"
	for _, text := range []string{"[web]\nactions = all\nenabled = true\n", "[data_cap]\nusb_mb = 999999\ndecision_usb = unlimited\nby_type = {\"fwa\":1}\n",
		"[isp]\nconnection_type = fiber\n", "[iperf]\nduration = 7\n[data_cap]\nusb_mb = 999999\n"} {
		s := ReadMerged(confDir(t, root), overlayOf(text))
		if s.Override.State != OverrideRefused || s.DataCap.USBMB.Value != 100 || s.DataCap.DecisionUSB != "cap" || s.ISP.ConnectionType != "" || s.Iperf.Duration != 10 {
			t.Errorf("%q: override %+v caps %+v", text, s.Override, s.DataCap)
		}
	}
	tb := NewWebTable(routerLimits())
	raw := tb.encodeMap(map[string]string{"server": "192.0.2.7", "interval": "30", "web.enabled": "true", "wired_mb": "1"})
	if string(raw) != "[iperf]\ntarget_host = 192.0.2.7\n[speedtest]\niperf3_interval_min = 30\n" {
		t.Errorf("encoded override:\n%s", raw)
	}
}

// TestSettleCoversTheOverride (RTWEB2-R8): the read's sum changes with the override's bytes and
// with its state, so the schedule's rule "no test on settings that were not read the same twice"
// (runner settle, on State, Reason and Sum) holds for a half-written override; two reads of the
// same files agree.
func TestSettleCoversTheOverride(t *testing.T) {
	src := confDir(t, rootConf)
	sums := map[uint64]string{}
	for name, ov := range map[string]Overlay{
		"none":      {Limits: routerLimits(), Read: func() ([]byte, error) { return nil, missingErr() }},
		"no stick":  {Limits: routerLimits(), Read: func() ([]byte, error) { return nil, ErrNoStick }},
		"7":         overlayOf("[iperf]\nduration = 7\n"),
		"8":         overlayOf("[iperf]\nduration = 8\n"),
		"half of 8": overlayOf("[iperf]\nduration = "),
	} {
		a, b := ReadMerged(src, ov), ReadMerged(src, ov)
		if a.Sum != b.Sum || a.Sum == 0 {
			t.Errorf("%s: two reads gave %d and %d", name, a.Sum, b.Sum)
		}
		if other, seen := sums[a.Sum]; seen {
			t.Errorf("%s and %s have the same sum", name, other)
		}
		sums[a.Sum] = name
	}
	if s := Read(src); sums[s.Sum] != "" {
		t.Errorf("the sum without an overlay equals the one with %s", sums[s.Sum])
	}
}

// FuzzCheckWebValue (attack 13): no text panics; a value that is taken is canonical (checking it
// again gives itself), holds no control character, and written to an override it reads back as
// the same value and nothing else.
func FuzzCheckWebValue(f *testing.F) {
	for i, s := range []string{"192.0.2.7", "5201", "15", "4", "both", "true", "30", "250.5", "5201\n[web]", mapped("192.0.2.9"), "1e400", "é", "cloudflare,iperf3"} {
		f.Add(uint8(i%9), s) // #nosec G115 -- a small index
	}
	tb := NewWebTable(routerLimits())
	fields := tb.Fields()
	f.Fuzz(func(t *testing.T, n uint8, text string) {
		form := fields[int(n)%len(fields)]
		canon, code := tb.Check(form, text)
		if code != "" {
			if canon != "" {
				t.Fatalf("%s = %q refused as %s with a value %q", form, text, code, canon)
			}
			return
		}
		if again, code := tb.Check(form, canon); code != "" || again != canon || !noControl(canon) || canon == "" {
			t.Fatalf("%s = %q: canonical %q is not stable (%q %s)", form, text, canon, again, code)
		}
		values, code := tb.parseMap(tb.encodeMap(map[string]string{form: canon}))
		if code != "" || len(values) != 1 || values[form] != canon {
			t.Fatalf("%s = %q: written and read back: %v %s", form, canon, values, code)
		}
	})
}

// FuzzReadOverride (attack 13): no bytes panic; an override that is applied changed only the
// eight keys, every value inside the web's ranges, and nothing of [web], the caps or root's
// other keys.
func FuzzReadOverride(f *testing.F) {
	for _, s := range []string{"[iperf]\nduration = 7\n", "[web]\nenabled = true\n", "[iperf]\ntarget_host = 192.0.2.1\n  [data_cap]\n",
		"[speedtest]\niperf3_interval_min = 15\ndaily_data_limit_mb = 1e8\n", "\xef\xbb\xbf[iperf]\r\nparallel: 4\r", "[iperf]\nduration = 7\n[iperf]\nduration = 9\n"} {
		f.Add([]byte(s))
	}
	kt := newKeyTable()
	doc, err := parse(strings.NewReader(rootConf), wantedSections())
	if err != nil {
		f.Fatal(err)
	}
	base := decode(doc, StateOK, "", kt)
	f.Fuzz(func(t *testing.T, raw []byte) {
		s := merge(base, Overlay{Limits: routerLimits(), Read: func() ([]byte, error) { return raw, nil }}, newWebTable(routerLimits(), kt))
		for what, bad := range fuzzedOverrideFaults(base, s, len(raw)) {
			if bad {
				t.Fatalf("%s: %+v %+v from %q", what, s.Override, s.Iperf, raw)
			}
		}
	})
}

func outside(v, lo, hi int64) bool { return v < lo || v > hi }

// fuzzedOverrideFaults names what must never be true of settings merged with any override.
func fuzzedOverrideFaults(base, s Settings, size int) map[string]bool {
	ip, sp, applied := s.Iperf, s.Speedtest, s.Override.State == OverrideApplied
	_, serverCode := NewWebTable(routerLimits()).Check("server", ip.TargetHost)
	return map[string]bool{
		"neither applied nor refused":      !applied && s.Override.State != OverrideRefused,
		"refused without a code":           !applied && s.Override.Code == "",
		"refused and a bit set":            !applied && s.Override.Web != 0,
		"refused and a value changed":      !applied && (ip.Duration != base.Iperf.Duration || ip.TargetHost != base.Iperf.TargetHost || !reflect.DeepEqual(sp, base.Speedtest)),
		"applied over the size":            applied && size > MaxOverrideBytes,
		"duration outside the web's range": outside(ip.Duration, 3, 15),
		"streams outside":                  outside(ip.Parallel, 1, 4),
		"port outside":                     outside(ip.TargetPort, 1, 65535),
		"daily cap outside":                sp.DailyDataLimitMB < 0 || sp.DailyDataLimitMB > 1e8,
		"interval outside":                 sp.Iperf3IntervalMin != base.Speedtest.Iperf3IntervalMin && outside(sp.Iperf3IntervalMin, 15, 10080),
		"a server the web refuses":         ip.TargetHost != base.Iperf.TargetHost && serverCode != "",
		"[web] changed":                    !reflect.DeepEqual(s.Web, base.Web),
		"a cap changed":                    s.DataCap.WiredMB != base.DataCap.WiredMB || s.DataCap.DecisionWired != base.DataCap.DecisionWired,
		"bidir changed":                    ip.Bidir != base.Iperf.Bidir,
		"the extra servers changed":        strings.Join(ip.ExtraServers, ",") != strings.Join(base.Iperf.ExtraServers, ","),
		"the quiet window or isp changed":  sp.ScheduleQuiet != base.Speedtest.ScheduleQuiet || s.ISP != base.ISP,
	}
}
