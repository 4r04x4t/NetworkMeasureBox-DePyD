package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/config/mask"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// TestRestoreIDsBounded: restore ids never pile up: expired ones are dropped and at most
// MaxRestoreIDs are held, the oldest giving way; the newest still works (B16; security review).
func TestRestoreIDsBounded(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	held := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.restoreIDs)
	}
	var last string
	for range 20000 {
		id, err := s.BeginRestore("owner")
		if err != nil {
			t.Fatal(err)
		}
		last = id
	}
	if n := held(); n > MaxRestoreIDs {
		t.Fatalf("%d ids held", n)
	}
	b.clock.Advance(RestoreIDLife)
	fresh, err := s.BeginRestore("owner")
	if err != nil || held() != 1 {
		t.Fatalf("expired ids kept: %d %v", held(), err)
	}
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8081\n"), fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8082\n"), last); err == nil {
		t.Fatal("an expired id worked")
	}
	oldest, _ := s.BeginRestore("owner")
	b.clock.Advance(time.Minute)
	var newest string
	for range MaxRestoreIDs {
		newest, _ = s.BeginRestore("owner")
	}
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8083\n"), oldest); err == nil {
		t.Fatal("the oldest id was not the one dropped")
	}
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8084\n"), newest); err != nil {
		t.Fatal(err)
	}
}

func refusedCodes(res ImportResult) map[string]string {
	out := map[string]string{}
	for _, is := range res.Refused {
		out[is.Key] = is.Code
	}
	return out
}

// TestChannelBinding: Update only through the adapters of api, cli, bot, system and migration;
// S-01's first-start adapter only for [uplink_trust] networks while first start is open;
// config.import only in the pairs partial/{bootcopy,usb,restore,firststart}, whole/restore,
// reset/reset; firststart partial only for a generated key that is missing (C01-R10, O-F04-176,
// O-F04-191).
func TestChannelBinding(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	for _, ch := range []string{"bootcopy", "usb", "restore", "firststart", "reset", "revert", "collector", "x", ""} {
		if _, err := update(s, ch, set("iperf.duration", "20")); !errors.Is(err, ErrChannel) {
			t.Errorf("Update through %q: %v", ch, err)
		}
	}
	for _, ch := range updateChannels {
		if _, err := update(s, ch, set("iperf.duration", "20")); errors.Is(err, ErrChannel) {
			t.Errorf("Update through %q refused by binding", ch)
		}
	}
	open := true
	fw := s.FirstStartWriter(func() bool { return open })
	if _, err := fw.Update(t.Context(), []Change{set("iperf.duration", "21")}); !errors.Is(err, ErrChannel) {
		t.Errorf("first-start adapter set another key: %v", err)
	}
	if _, err := fw.Update(t.Context(), []Change{set(keyTrustNetworks, "")}); errors.Is(err, ErrChannel) {
		t.Errorf("first-start adapter refused its key while open: %v", err)
	}
	open = false
	if _, err := fw.Update(t.Context(), []Change{set(keyTrustNetworks, "")}); !errors.Is(err, ErrChannel) {
		t.Errorf("first-start adapter after first start: %v", err)
	}
	bad := [][2]string{{ModeWhole, "usb"}, {ModeWhole, "bootcopy"}, {ModeReset, "api"}, {ModePartial, "reset"},
		{ModePartial, "api"}, {ModePartial, "revert"}, {"merge", "restore"}, {ModeWhole, "firststart"}}
	for _, p := range bad {
		if _, err := s.Import(t.Context(), p[0], p[1], []byte("[web]\nport = 8081\n"), ""); !errors.Is(err, ErrInvalidPair) {
			t.Errorf("Import %v: %v", p, err)
		}
	}
	res, err := s.Import(t.Context(), ModePartial, ChannelFirstStart, []byte("[network]\nwifi_ssid = NMB-Example\n[web]\nport = 8099\n"), "")
	if err != nil || get(t, s, "network.wifi_ssid") != "NMB-Example" || refusedCodes(res)["web.port"] != codeWriter {
		t.Fatalf("firststart partial: %+v %v", res, err)
	}
	res, err = s.Import(t.Context(), ModePartial, ChannelFirstStart, []byte("[network]\nwifi_ssid = Other-Example\n"), "")
	if err != nil || refusedCodes(res)["network.wifi_ssid"] != codeWriter {
		t.Fatalf("firststart over a set generated key: %+v %v", res, err)
	}
}

// TestRestoreIdSingleUse: a whole import needs a restore id from BeginRestore; it is used once,
// expires after RestoreIDLife and is void in a new store (B16); a refused one writes nothing.
func TestRestoreIdSingleUse(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	whole := []byte("[web]\nport = 8081\n\n[later_section]\nkept = 1\n")
	for _, id := range []string{"", "00"} {
		if _, err := s.ImportWhole(t.Context(), whole, id); !errors.Is(err, ErrRestoreID) {
			t.Fatalf("no id %q: %v", id, err)
		}
	}
	id, err := s.BeginRestore("owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(t.Context(), ModeWhole, ChannelRestore, whole, id); err != nil {
		t.Fatal(err)
	}
	if b.read() != string(whole) {
		t.Fatalf("whole restore wrote %q", b.read())
	}
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8082\n"), id); !errors.Is(err, ErrRestoreID) {
		t.Fatalf("second use: %v", err)
	}
	late, _ := s.BeginRestore("owner")
	b.clock.Advance(RestoreIDLife)
	if _, err := s.ImportWhole(t.Context(), []byte("[web]\nport = 8083\n"), late); !errors.Is(err, ErrRestoreID) {
		t.Fatalf("expired id: %v", err)
	}
	kept, _ := s.BeginRestore("owner")
	_ = s.Close()
	s2 := b.open()
	if _, err := s2.ImportWhole(t.Context(), []byte("[web]\nport = 8084\n"), kept); !errors.Is(err, ErrRestoreID) {
		t.Fatalf("id of another run: %v", err)
	}
	if b.read() != string(whole) {
		t.Fatal("a refused restore wrote")
	}
}

// TestImportPartialOrder: the rules and order of an import (F-04a 3.8.1, O-F04-167): an unedited
// boot copy with one edited ordinary key changes and reports exactly that key; marks and
// unchanged values report nothing; unknown keys and sections, a reserved section, access keys
// and bad types are refused by name; an empty secret over a set one is kept, an empty personal
// value is applied; [usb_import] is never imported; keys missing from the text stay.
func TestImportPartialOrder(t *testing.T) {
	cur := "[web]\nport = 8080\n\n[network]\npppoe_password = p4ss-example\nwifi_ssid = NMB-Example\n\n[iperf]\nduration = 17\n"
	b := newBed(t)
	b.write(cur)
	s := b.open()
	copyText := strings.Replace(string(mask.BootCopyText([]byte(cur), []string{"h"})), "duration = 17", "duration = 20", 1)
	res, err := s.ImportPartial(t.Context(), []byte(copyText), ChannelBootCopy)
	if err != nil || !slices.Equal(res.Changed, []string{"iperf.duration"}) || len(res.Refused) != 0 || len(res.Kept) != 0 {
		t.Fatalf("unedited copy plus one key: %+v %v", res, err)
	}
	text := "[web]\nport = 8080\nauth_enabled = false\n[network]\npppoe_password =\nwifi_ssid =\n" +
		"no_such_key = 1\n[no_such_section]\nk = v\n[sandbox]\ndefault_web = x\n[usb_import]\nenabled = false\n" +
		"[iperf]\nduration = 999\n"
	res, err = s.ImportPartial(t.Context(), []byte(text), ChannelUSB)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"web.auth_enabled": codeWriter, "network.no_such_key": codeUnknown,
		"no_such_section.k": codeUnknownSection, "sandbox.default_web": codeUnknown}
	checkImportOrder(t, b, s, res, want)
}

// checkImportOrder checks the result of TestImportPartialOrder's second import.
func checkImportOrder(t *testing.T, b *bed, s *Store, res ImportResult, want map[string]string) {
	t.Helper()
	got := refusedCodes(res)
	for k, c := range want {
		if got[k] != c {
			t.Errorf("%s refused with %q, want %q (all %v)", k, got[k], c, got)
		}
	}
	if got["iperf.duration"] == "" || len(got) != len(want)+1 {
		t.Errorf("refused %v", got)
	}
	if !slices.Equal(res.Kept, []string{"network.pppoe_password"}) || strings.Contains(b.read(), "wifi_ssid") ||
		get(t, s, "iperf.duration") != "20" || get(t, s, "web.port") != "8080" || s.Snapshot().Secret("network.pppoe_password").Reveal() != "p4ss-example" {
		t.Fatalf("kept %v, file %q", res.Kept, b.read())
	}
	if _, err := s.ImportPartial(t.Context(), make([]byte, MaxPartialBytes+1), ChannelUSB); codeOf(err) != codeTooLarge {
		t.Fatalf("one byte over: %v", err)
	}
	if strings.Contains(b.read(), KeepMark) || strings.Contains(b.read(), "usb_import") {
		t.Fatalf("the mark or [usb_import] was stored: %q", b.read())
	}
}

// TestImportRulesRefuseKeys: a refusing rule the merged result breaks refuses the keys of that
// rule the import changes; the others are applied; a rule the file already breaks refuses no
// key the import does not change of it (O-F04-168, O-F04-179; rules/import-multi-key).
func TestImportRulesRefuseKeys(t *testing.T) {
	b := newBed(t)
	b.write("[iperf]\nduration = 17\n")
	s := b.open()
	res, err := s.ImportPartial(t.Context(), []byte("[wifi_uplink]\nenabled = true\n[iperf]\nduration = 20\n"), ChannelUSB)
	if err != nil || refusedCodes(res)["wifi_uplink.enabled"] != "rule:R-WU" || get(t, s, "iperf.duration") != "20" ||
		get(t, s, "wifi_uplink.enabled") == "true" {
		t.Fatalf("%+v %v %q", res, err, b.read())
	}
	b.write("[smtp]\nenabled = true\n")
	s2 := b.open()
	res, err = s2.ImportPartial(t.Context(), []byte("[iperf]\nduration = 21\n"), ChannelUSB)
	if err != nil || len(res.Refused) != 0 || get(t, s2, "iperf.duration") != "21" {
		t.Fatalf("pre-broken file, other key: %+v %v", res, err)
	}
	res, err = s2.ImportPartial(t.Context(), []byte("[smtp]\nfrom_addr = nmb@example.org\n"), ChannelUSB)
	if err != nil || refusedCodes(res)["smtp.from_addr"] != "rule:R-SMTP" {
		t.Fatalf("pre-broken file, a key of the rule that leaves it broken: %+v %v", res, err)
	}
}

// TestResetRemovesVersions: Reset writes the given text and leaves no kept version and no
// pending.json (B19); it may replace an unreadable file that Update may not (O-F04-008).
func TestResetRemovesVersions(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	if _, err := update(s, "api", set("web.port", "8081")); err != nil {
		t.Fatal(err)
	}
	timed(t, s, "web.port", "8082", time.Minute)
	if _, err := s.Import(t.Context(), ModeReset, ChannelReset, []byte("[network]\nwifi_psk = g3n3r4t3d-example\n"), ""); err != nil {
		t.Fatal(err)
	}
	if vs, _ := s.Versions(); len(vs) != 0 {
		t.Fatalf("versions left: %v", vs)
	}
	if _, ok := b.record(); ok || get(t, s, "web.port") != "80" && get(t, s, "web.port") == "8082" {
		t.Fatal("pending record left or old value")
	}
	_ = s.Close()
	if err := os.Remove(b.file()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), b.file()); err != nil {
		t.Fatal(err)
	}
	s2 := b.openWith(false)
	if _, err := update(s2, "api", set("web.port", "8083")); codeOf(err) != codeNoFile {
		t.Fatalf("Update over an unreadable file: %v", err)
	}
	if _, err := s2.Reset(t.Context(), nil); err != nil {
		t.Fatalf("Reset over an unreadable file: %v", err)
	}
	if fi, err := os.Lstat(b.file()); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the link is still there: %v", err)
	}
}

// TestBootCopyTakeOverAtStart: at the start-up step only, an edited boot copy is applied as a
// partial import; an unedited one changes nothing (F-04a 3.8.2, F04a-R15, REQ-CL-0323).
func TestBootCopyTakeOverAtStart(t *testing.T) {
	b := newPendBed(t)
	b.write("[iperf]\nduration = 17\n")
	asked := 0
	edited := false
	copyText := []byte("[iperf]\nduration = 30\n")
	open := func(startup bool) *Store {
		opts := b.options()
		opts.Startup = startup
		opts.BootCopy = func(context.Context) (BootCopyAnswer, error) {
			asked++
			return BootCopyAnswer{Edited: edited, Text: copyText}, nil
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	if s := open(true); get(t, s, "iperf.duration") != "17" || asked != 1 {
		t.Fatal("an unedited copy was taken over")
	}
	edited = true
	if s := open(false); get(t, s, "iperf.duration") != "17" || asked != 1 {
		t.Fatal("the copy was asked outside the start-up step")
	}
	if s := open(true); get(t, s, "iperf.duration") != "30" || asked != 2 {
		t.Fatal("an edited copy was not taken over at start-up")
	}
}

// fuzzStore is a store on a fresh bed for one fuzz input.
func fuzzStore(t *testing.T, text string) (*bed, *Store) {
	b := newBed(t)
	b.write(text)
	return b, b.open()
}

// FuzzImport: an import never changes a key the text does not name and never stores the mark
// (REQ-RM-1078, F-04a 3.8.1).
func FuzzImport(f *testing.F) {
	f.Add("[iperf]\nduration = 20\n[web]\nport = __KEEP_CURRENT__\n")
	f.Add("[network]\nwifi_psk =\n[wifi_uplink]\nenabled = true\n")
	f.Add("[x]\ny = z\n[web]\nauth_enabled = false\n")
	const cur = "[web]\nport = 8080\n\n[iperf]\nduration = 17\n\n[network]\nwifi_psk = x7x7x7x7x7x7\n"
	f.Fuzz(func(t *testing.T, text string) {
		b, s := fuzzStore(t, cur)
		res, err := s.ImportPartial(t.Context(), []byte(text), ChannelUSB)
		if err != nil && codeOf(err) != codeTooLarge && codeOf(err) != codeSaveFail {
			t.Fatalf("import error %v", err)
		}
		named := keyNames(ini.Parse([]byte(text)))
		for _, name := range diffNames([]byte(cur), []byte(b.read())) {
			if !named[name] {
				t.Fatalf("%s changed but not named (result %+v)", name, res)
			}
		}
		if strings.Contains(b.read(), KeepMark) {
			t.Fatal("the mark was stored")
		}
	})
}

// FuzzChangeSet: a change set is refused with nothing written, or the saved values are the
// model's (REQ-RM-1078, F-04a 3.10.1).
func FuzzChangeSet(f *testing.F) {
	f.Add("web.port", "8081", "iperf.duration", "20")
	f.Add("web.port", "x", "iperf.duration", "20")
	f.Add("web.port", KeepMark, "no.key", "1")
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string) {
		const cur = "[web]\nport = 8080\n\n[iperf]\nduration = 17\n"
		b, s := fuzzStore(t, cur)
		_, err := update(s, "api", set(k1, v1), set(k2, v2))
		if err != nil {
			if b.read() != cur {
				t.Fatalf("refused %v but wrote %q", err, b.read())
			}
			return
		}
		want := map[string]string{}
		for _, c := range []Change{set(k1, v1), set(k2, v2)} {
			if c.Value != KeepMark {
				k, _ := b.tab.Lookup(c.Key)
				want[c.Key] = value.Check(k, c.Value).Text // the last change of a key counts
			}
		}
		for key, w := range want {
			if k, _ := b.tab.Lookup(key); k.Class == schema.ClassSecret {
				continue
			}
			if got, ok := s.Snapshot().Get(key); !ok || got != w {
				t.Fatalf("%s = %q, want %q", key, got, w)
			}
		}
	})
}
