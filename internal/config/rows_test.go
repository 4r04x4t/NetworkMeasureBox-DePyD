package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

// TestLoadRulesInSnapshot: the published snapshot carries the load-time rule warnings, and a
// cap decision without its number reads as undecided, while a save still refuses it (KF-0294,
// O-F04-161).
func TestLoadRulesInSnapshot(t *testing.T) {
	b := newBed(t)
	b.write("[data_cap]\ndecision_wifi = cap\n")
	s := b.open()
	if v, _ := s.Snapshot().Get("data_cap.decision_wifi"); v != "" {
		t.Fatalf("decision_wifi = %q, want undecided", v)
	}
	if !hasIssue(s.Snapshot().Issues(), "data_cap.decision_wired", "rule:R-CAP", 0, "warn") {
		t.Fatalf("issues %+v", s.Snapshot().Issues())
	}
	if _, err := update(s, "api", set("data_cap.decision_usb", "cap")); codeOf(err) != "rule:R-CAP" {
		t.Fatalf("save of a cap without its number: %v", err)
	}
}

// fileIssues are the snapshot's issues of the file itself, without the status warnings of
// cross-key rules and generated_missing (a defaults-only file breaks R-WIFI and lacks the
// generated keys until first start).
func fileIssues(s *Store) []Issue {
	var out []Issue
	for _, is := range s.Snapshot().Issues() {
		if !strings.HasPrefix(is.Code, "rule:") && is.Code != codeGeneratedMissing {
			out = append(out, is)
		}
	}
	return out
}

// TestRuntimeValuesNeverWritten: an invalid [web] port or host reads as the default, and a later
// save of another key leaves their lines as they were: the run-time fallback is never written
// (KF-0061, REQ-RM-1172, REQ-CL-0434; F-04a 3.10.6).
func TestRuntimeValuesNeverWritten(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = not-a-port\nhost = 999.1.1.1\n\n[iperf]\nduration = 17\n")
	s := b.open()
	k, _ := b.tab.Lookup("web.port")
	if get(t, s, "web.port") != k.Default {
		t.Fatalf("invalid port reads as %s", get(t, s, "web.port"))
	}
	if _, err := update(s, "api", set("iperf.duration", "20")); err != nil {
		t.Fatal(err)
	}
	if text := b.read(); !strings.Contains(text, "port = not-a-port") || !strings.Contains(text, "host = 999.1.1.1") {
		t.Fatalf("a run-time fallback was written: %q", text)
	}
}

// TestResetReadable: a file Reset writes is read back without issues by a new store, the
// defaults with no text (REQ-CL-0436).
func TestResetReadable(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	for _, text := range [][]byte{nil, []byte("[network]\nwifi_psk = g3n3r4t3d-example\n")} {
		if _, err := s.Reset(t.Context(), text); err != nil {
			t.Fatal(err)
		}
		s2 := b.open()
		if state, _ := s2.Snapshot().State(); state != StateOK || len(fileIssues(s2)) != 0 {
			t.Fatalf("after Reset: %s %+v", state, s2.Snapshot().Issues())
		}
		_ = s2.Close()
	}
}

// TestWriterRestrictions: every access key is written by api and cli only (plus the named
// exceptions of keys.json: firststart, migration), ookla_terms_accepted by api only; the bot
// is refused for each (O-F04-157, O-F04-177, REQ-CL-0102).
func TestWriterRestrictions(t *testing.T) {
	allowed := []string{"api", "cli", "firststart", "migration"}
	for _, k := range schema.Load().Keys() {
		if !k.AccessKey {
			continue
		}
		for _, w := range k.Writers {
			if !slices.Contains(allowed, w) {
				t.Errorf("access key %s written by %s", k.Name, w)
			}
		}
	}
	if k, _ := schema.Load().Lookup("speedtest.ookla_terms_accepted"); !slices.Equal(k.Writers, []string{"api"}) {
		t.Fatalf("ookla_terms_accepted writers %v", k.Writers)
	}
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	for _, key := range []string{"web.auth_enabled", "speedtest.ookla_terms_accepted"} {
		if _, err := update(s, "bot", set(key, "true")); codeOf(err) != codeWriter {
			t.Errorf("%s from bot: %v", key, err)
		}
	}
	if _, err := update(s, "cli", set("speedtest.ookla_terms_accepted", "true")); codeOf(err) != codeWriter {
		t.Errorf("ookla_terms_accepted from cli: %v", err)
	}
}

// TestWriterCollectorRefused: the channel collector writes no key: no key lists it, and its
// adapter is refused (O-F04-178, REQ-RE-0165).
func TestWriterCollectorRefused(t *testing.T) {
	for _, k := range schema.Load().Keys() {
		if slices.Contains(k.Writers, "collector") {
			t.Errorf("%s lists collector", k.Name)
		}
	}
	b := newBed(t)
	b.write("[collector]\nenabled = false\n")
	s := b.open()
	if _, err := update(s, "collector", set("collector.enabled", "true")); !errors.Is(err, ErrChannel) {
		t.Fatalf("collector channel: %v", err)
	}
	if _, err := s.Import(t.Context(), ModePartial, "collector", []byte("[collector]\nenabled = true\n"), ""); !errors.Is(err, ErrInvalidPair) {
		t.Fatalf("collector import: %v", err)
	}
}

// TestEnumsCheckedOnRead: an enum word outside the allowed list is reported with its key and
// line and reads as the default (KF-0272).
func TestEnumsCheckedOnRead(t *testing.T) {
	b := newBed(t)
	b.write("[data_cap]\ndecision_wifi = rm -rf\n")
	s := b.open()
	k, _ := b.tab.Lookup("data_cap.decision_wifi")
	if v, _ := s.Snapshot().Get(k.Name); v != k.Default {
		t.Fatalf("value %q", v)
	}
	if !slices.ContainsFunc(s.Snapshot().Issues(), func(is Issue) bool { return is.Key == k.Name && is.Line == 2 }) {
		t.Fatalf("issues %+v", s.Snapshot().Issues())
	}
}

// TestSchemaNotSetMarks: the contracted and guaranteed speeds default to 0, which Schema marks
// "not set" so no form pre-fills a number; other numeric defaults are not marked (REQ-CL-0203,
// REQ-CL-0099).
func TestSchemaNotSetMarks(t *testing.T) {
	b := newBed(t)
	b.write("")
	marked := map[string]bool{}
	for _, k := range b.open().Schema() {
		if k.Name == "speedtest.user_agent_mode" {
			t.Errorf("Schema lists the removed key %s", k.Name)
		}
		if k.NotSet {
			marked[k.Name] = true
		}
	}
	want := []string{"isp.contract_down_mbps", "isp.contract_up_mbps", "isp.guaranteed_down_mbps", "isp.guaranteed_up_mbps"}
	if len(marked) != len(want) {
		t.Fatalf("marked %v", marked)
	}
	for _, n := range want {
		if !marked[n] {
			t.Errorf("%s not marked", n)
		}
	}
}

// TestNoExampleCopied: a first start writes the keys.json defaults and generated values only:
// the store never reads the example file, and the defaults hold no example line data
// (KF-0295, REQ-CL-0099).
func TestNoExampleCopied(t *testing.T) {
	re := regexp.MustCompile(`nmb\.conf\.example|usb-import\.example`)
	names, _ := filepath.Glob("*.go")
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		src, err := os.ReadFile(n) // #nosec G304 -- a source file of this package
		if err != nil {
			t.Fatal(err)
		}
		if re.Match(src) {
			t.Errorf("%s names the example file", n)
		}
	}
	d := schema.Load()
	for _, n := range []string{"isp.name", "isp.account_id", "isp.circuit_id", "isp.contract_down_mbps", "isp.contract_up_mbps"} {
		k, _ := d.Lookup(n)
		if k.Default != "" && k.Default != "0.0" && k.Default != "0" {
			t.Errorf("%s default %q", n, k.Default)
		}
	}
}

// TestBadValuesLoggedEverywhere: every value replaced by its default is listed by key and line
// in the snapshot's issues and the status (C01-R03, KF-0297).
func TestBadValuesLoggedEverywhere(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = x\n\n[iperf]\nduration = 999\n\n[data_cap]\ndecision_wifi = maybe\n")
	s := b.open()
	st := s.Status()
	for _, key := range []string{"web.port", "iperf.duration", "data_cap.decision_wifi"} {
		inSnap := slices.ContainsFunc(s.Snapshot().Issues(), func(is Issue) bool { return is.Key == key && is.Line > 0 })
		inStatus := slices.ContainsFunc(st.Issues, func(is IssueOut) bool { return is.Key == key && is.Line > 0 })
		if !inSnap || !inStatus {
			t.Errorf("%s: snapshot %v status %v", key, inSnap, inStatus)
		}
	}
}

// TestEveryKeyHasManualEntry: every active key names its manual entry config.<section>.<key>
// (REQ-CT-0008; F-04f 4.2.2).
func TestEveryKeyHasManualEntry(t *testing.T) {
	for _, k := range schema.Load().Keys() {
		if k.Status == schema.StatusActive && k.Doc != "config."+k.Name {
			t.Errorf("%s: doc %q", k.Name, k.Doc)
		}
	}
}

// TestChangelogItems: every removed or compat-ignored key of keys.json is listed in the key
// table's documentation, the source of the changelog items P-13 copies (REQ-RM-1241; F-04a
// 3.13).
func TestChangelogItems(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "spec", "config", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, k := range schema.Load().Keys() {
		if k.Status == schema.StatusActive || k.Status == "alias" {
			continue
		}
		n++
		if !strings.Contains(string(doc), "`["+k.Section+"] "+k.Key+"` | "+string(k.Status)+" |") {
			t.Errorf("%s (%s) is not in spec/config/README.md", k.Name, k.Status)
		}
	}
	if n == 0 {
		t.Fatal("no removed key found")
	}
}

// TestBootPartitionFromLayout: without a boot partition the wiring hands no sync and the status
// says boot_copy none; with one it says synced, and pending while a request waits (F-04a 3.7
// point 1, O-F04-012).
func TestBootPartitionFromLayout(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	if st := b.open().Status(); st.BootCopy != "none" {
		t.Fatalf("no partition: %s", st.BootCopy)
	}
	opts := b.options()
	opts.BootCopySync = func(context.Context) error { return nil }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if st := s.Status(); st.BootCopy != "synced" {
		t.Fatalf("partition: %s", st.BootCopy)
	}
	if _, err := update(s, "api", set("web.port", "8081")); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.BootCopy != "pending" {
		t.Fatalf("after a save: %s", st.BootCopy)
	}
}

// TestAddressChecksUseClassifier: every private/unicast check in C-01's packages goes through
// value/addrclass.go; netip's classification methods appear nowhere else (KF-0317).
func TestAddressChecksUseClassifier(t *testing.T) {
	re := regexp.MustCompile(`\.(IsPrivate|IsLoopback|IsMulticast|IsLinkLocalUnicast|IsLinkLocalMulticast|IsGlobalUnicast|IsUnspecified|IsInterfaceLocalMulticast)\(`)
	found := 0
	for _, n := range sourceFiles(".", "ini", "mask", "value", "migrate", "bridgemode", "schema") {
		src, err := os.ReadFile(n) // #nosec G304 -- a source file of C-01
		if err != nil {
			t.Fatal(err)
		}
		if !re.Match(src) {
			continue
		}
		if filepath.Base(n) != "addrclass.go" {
			t.Errorf("%s classifies addresses itself", n)
		}
		found++
	}
	if found != 1 {
		t.Fatalf("classifier files found: %d", found)
	}
}

// sourceFiles are the product sources (no tests) of the folders.
func sourceFiles(dirs ...string) []string {
	var out []string
	for _, dir := range dirs {
		names, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, n := range names {
			if !strings.HasSuffix(n, "_test.go") {
				out = append(out, n)
			}
		}
	}
	return out
}
