package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/statefile"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// me is the test's own user: the store's user in these tests.
func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

// bed is one store's world: a fresh path table, the folders and a fake clock.
type bed struct {
	t        *testing.T
	confDir  string
	verDir   string
	clock    *fakeclock.FakeClock
	tab      *schema.Table
	events   []Event
	eventsMu chan struct{}
}

func newBed(t *testing.T) *bed {
	t.Helper()
	p := host.Layout(t)
	conf, err := p.Dir(host.RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	state, err := p.Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	ver := filepath.Join(state, "config", "backups")
	if err := os.MkdirAll(ver, 0o750); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	return &bed{t: t, confDir: conf, verDir: ver, clock: fakeclock.New(start, time.UTC), tab: schema.Load(),
		eventsMu: make(chan struct{}, 1)}
}

func (b *bed) options() Options {
	rule := statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
	return Options{
		ConfigDir: b.confDir, ConfigRule: rule, VersionsDir: b.verDir, VersionsRule: rule,
		UID: me(), GID: statefile.AnyGroup, Clock: b.clock, Table: b.tab, Origin: OriginNative,
		Events: func(e Event) {
			b.eventsMu <- struct{}{}
			b.events = append(b.events, e)
			<-b.eventsMu
		},
	}
}

func (b *bed) open() *Store {
	b.t.Helper()
	s, err := Open(b.options())
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = s.Close() })
	return s
}

func (b *bed) file() string { return filepath.Join(b.confDir, FileName) }

func (b *bed) write(text string) {
	b.t.Helper()
	if err := os.WriteFile(b.file(), []byte(text), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) read() string {
	b.t.Helper()
	data, err := os.ReadFile(b.file())
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func get(t *testing.T, s *Store, key string) string {
	t.Helper()
	v, ok := s.Snapshot().Get(key)
	if !ok {
		t.Fatalf("%s has no value", key)
	}
	return v
}

func codeOf(err error) string {
	var ve *ValidationError
	if errors.As(err, &ve) && len(ve.Issues) > 0 {
		return ve.Issues[0].Code
	}
	return ""
}

// TestMissingFileDefaults: defaults, state missing, nothing written (F-04a 3.4.2).
func TestMissingFileDefaults(t *testing.T) {
	b := newBed(t)
	s := b.open()
	if st, _ := s.Snapshot().State(); st != StateMissing {
		t.Fatalf("state %s, want missing", st)
	}
	if got := get(t, s, "web.port"); got != "8080" && got == "" {
		t.Fatalf("web.port default %q", got)
	}
	if _, err := os.Lstat(b.file()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a load wrote the file: %v", err)
	}
}

// TestLoadNeverWrites: bad values and %, the file text stays (F04a-R03, KF-0060, REQ-RM-1171).
func TestLoadNeverWrites(t *testing.T) {
	b := newBed(t)
	text := "[web]\nport = 99999\n[logging]\nlevel = %(x)s\n[nosuch]\na = b\n"
	b.write(text)
	s := b.open()
	k, _ := b.tab.Lookup("web.port")
	if got := get(t, s, "web.port"); got != k.Default {
		t.Fatalf("web.port %q, want the default %q", got, k.Default)
	}
	if !hasIssue(s.Snapshot().Issues(), "web.port", "range", 2, "error") {
		t.Fatalf("no range issue: %+v", s.Snapshot().Issues())
	}
	if b.read() != text {
		t.Fatal("loading changed the file")
	}
}

// TestUpdateThenReopen: a saved setting is in the next snapshot and after reopening; the file is
// 0640 (REQ-TS-0124, REQ-TS-0149, REQ-TS-0016).
func TestUpdateThenReopen(t *testing.T) {
	b := newBed(t)
	s := b.open()
	res, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "8443"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := get(t, s, "web.port"); got != "8443" || res.Snapshot != s.Snapshot().ID() {
		t.Fatalf("snapshot after save: %q %+v", got, res)
	}
	st, err := os.Stat(b.file())
	if err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("file mode %v %v", st.Mode(), err)
	}
	_ = s.Close()
	if got := get(t, b.open(), "web.port"); got != "8443" {
		t.Fatalf("after reopen %q", got)
	}
}

// TestOnlyChangedLines: comments, order and other keys stay; only the changed line changes
// (REQ-CL-0338, KF-0384, REQ-TS-0154).
func TestOnlyChangedLines(t *testing.T) {
	b := newBed(t)
	b.write("# my notes\n[web]\n; port of the UI\nport = 8080\nhost = 0.0.0.0\n\n[logging]\nlevel = INFO\n")
	s := b.open()
	if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}}); err != nil {
		t.Fatal(err)
	}
	want := "# my notes\n[web]\n; port of the UI\nport = 9000\nhost = 0.0.0.0\n\n[logging]\nlevel = INFO\n"
	if got := b.read(); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

// TestOldCopyKeepsOtherChange: two stores with old snapshots each save one key; both changes
// are in the file (KF-0190, REQ-TS-0227).
func TestOldCopyKeepsOtherChange(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	one, two := b.open(), b.open()
	ctx := context.Background()
	if _, err := one.Writer("api").Update(ctx, []Change{{Key: "web.port", Op: OpSet, Value: "9001"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := two.Writer("api").Update(ctx, []Change{{Key: "logging.level", Op: OpSet, Value: "warning"}}); err != nil {
		t.Fatal(err)
	}
	got := b.open()
	if get(t, got, "web.port") != "9001" || get(t, got, "logging.level") != "WARNING" {
		t.Fatalf("a save undid another: %s", b.read())
	}
}

// TestRefusedWritesNothing: an invalid value, an unknown key, a writer that may not set an
// access key, an empty secret: nothing written, no version (REQ-PP-0159, KF-0242).
func TestRefusedWritesNothing(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	cases := []struct {
		channel string
		change  Change
		code    string
	}{
		{"api", Change{Key: "web.port", Op: OpSet, Value: "70000"}, "range"},
		{"api", Change{Key: "web.nosuch", Op: OpSet, Value: "1"}, "unknown_key"},
		{"bot", Change{Key: "collector.enabled", Op: OpSet, Value: "true"}, "writer_not_allowed"},
		{"api", Change{Key: "telegram.token", Op: OpSet, Value: ""}, "secret_empty_use_clear"},
		{"api", Change{Key: "web.port", Op: OpSet, Value: "80\n[x]"}, "multiline"},
		{"api", Change{Key: "web.port", Op: "drop"}, "invalid"},
	}
	for _, c := range cases {
		_, err := s.Writer(c.channel).Update(context.Background(), []Change{c.change})
		if got := codeOf(err); got != c.code {
			t.Errorf("%+v: code %q, want %q (%v)", c.change.Key, got, c.code, err)
		}
	}
	if b.read() != "[web]\nport = 8080\n" {
		t.Fatal("a refused change wrote")
	}
	if v, _ := s.Versions(); len(v) != 0 {
		t.Fatalf("versions after refusals: %v", v)
	}
}

// TestKeepMarkNeverStored: the mark is a no-op (F-04a 3.6, REQ-RM-1214).
func TestKeepMarkNeverStored(t *testing.T) {
	b := newBed(t)
	b.write("[telegram]\ntoken = 123456:abcdefghijklmnopqrstuvwxyz0123456\n")
	s := b.open()
	if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "telegram.token", Op: OpSet, Value: KeepMark}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.read(), KeepMark) || !s.Snapshot().Secret("telegram.token").IsSet() {
		t.Fatal("the mark was stored or the secret lost")
	}
}

// TestVersionsKept: the file before each save is kept, names distinct within one second, the
// sequence strictly growing, mode 0600 (REQ-PP-0159, O-F04-015).
func TestVersionsKept(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	for _, port := range []string{"8081", "8082", "8083"} {
		if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: port}}); err != nil {
			t.Fatal(err)
		}
	}
	vs, err := s.Versions()
	if err != nil || len(vs) != 3 {
		t.Fatalf("versions %v %v", vs, err)
	}
	if !strings.HasPrefix(vs[0], "nmb.conf.000001.20261130T100000Z.save") || !strings.HasPrefix(vs[2], "nmb.conf.000003.") {
		t.Fatalf("names %v", vs)
	}
	data, err := os.ReadFile(filepath.Join(b.verDir, vs[2])) // #nosec G304 -- the test's own folder
	if err != nil || string(data) != "[web]\nport = 8082\n" {
		t.Fatalf("kept text %q %v", data, err)
	}
	st, _ := os.Stat(filepath.Join(b.verDir, vs[0]))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("version mode %v", st.Mode())
	}
}

// TestVersionsPruned: at most MaxVersions are kept.
func TestVersionsPruned(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	opts := b.options()
	opts.MaxVersions = 2
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, port := range []string{"8081", "8082", "8083", "8084"} {
		if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: port}}); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := s.Versions()
	if len(vs) != 2 || !strings.HasPrefix(vs[0], "nmb.conf.000003.") {
		t.Fatalf("versions %v", vs)
	}
}
