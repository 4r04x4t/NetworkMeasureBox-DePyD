package config

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/config/bridgemode"
	"nmb/internal/pwhash"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// bridgeFacts is a settable facts source for the store.
type bridgeFacts struct {
	mu sync.Mutex
	f  bridgemode.Facts
}

func (b *bridgeFacts) get() bridgemode.Facts {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.f
}

func (b *bridgeFacts) set(f func(*bridgemode.Facts)) {
	b.mu.Lock()
	f(&b.f)
	b.mu.Unlock()
}

func newBridgeFacts(writer string) *bridgeFacts {
	return &bridgeFacts{f: bridgemode.Facts{
		Table: bridgemode.Table{States: map[string]bridgemode.State{"s2": {Version: "3",
			Components: map[string]string{"web": "python"}, Units: []string{"nmb-x.service"}}},
			PythonUnits: []string{"nmb-x.service"}},
		State: &bridgemode.StateFile{StateID: "s2", BridgeVersion: "3", Components: map[string]string{"web": "python"},
			NmbConfWriter: writer, NativeVersion: "v1", PythonCommit: "abc"},
		Units:      map[string]bridgemode.Unit{"nmb-x.service": {Present: true, Masked: true}},
		UnitsKnown: true, OwnVersion: "v1", SourceCommit: "abc"}}
}

func (b *pendBed) openBridge(f *bridgeFacts, startup bool) *Store {
	b.t.Helper()
	return b.openBridgeWith(f, startup, nil)
}

func (b *pendBed) openBridgeWith(f *bridgeFacts, startup bool, bootCopy func(context.Context) (BootCopyAnswer, error)) *Store {
	b.t.Helper()
	opts := b.options()
	opts.BootCopy = bootCopy
	opts.PendingDir, opts.PendingRule, opts.Startup = b.pendDir, b.options().ConfigRule, startup
	opts.Bridge = f.get
	opts.Events = func(e Event) {
		select {
		case b.kinds <- e.Kind + ":" + strings.Join(e.Keys, ","):
		default:
		}
	}
	s, err := Open(opts)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestBridgeReadsOnlyRefusesEveryWrite: in a Python-writes state every write path answers
// python_writes and writes nothing, reads go on (brief 3.8, O-F04-249); without a valid state
// the code is bridge_state_invalid.
func TestBridgeReadsOnlyRefusesEveryWrite(t *testing.T) {
	const text = "[web]\nport = 8080\n"
	for writer, code := range map[string]string{bridgemode.WriterPython: "python_writes", "": "bridge_state_invalid"} {
		b := newPendBed(t)
		b.write(text)
		f := newBridgeFacts(writer)
		if writer == "" {
			f.set(func(x *bridgemode.Facts) { x.State = nil })
		}
		asked := false
		s := b.openBridgeWith(f, true, func(context.Context) (BootCopyAnswer, error) { asked = true; return BootCopyAnswer{Edited: true}, nil })
		if get(t, s, "web.port") != "8080" || asked {
			t.Fatal("reads stopped, or the boot copy was asked while reading only")
		}
		_, err := update(s, "api", set("web.port", "8081"))
		_, err2 := s.ImportPartial(t.Context(), []byte("[web]\nport = 8082\n"), ChannelUSB)
		_, err3 := s.Reset(t.Context(), nil)
		_, err4 := s.Writer("api").UpdateTimed(t.Context(), []Change{set("web.port", "8083")}, time.Minute)
		for i, e := range []error{err, err2, err3, err4} {
			if codeOf(e) != code {
				t.Errorf("%s: write %d: %v", writer, i, e)
			}
		}
		if b.read() != text {
			t.Fatalf("%s: written %q", writer, b.read())
		}
	}
}

// TestBridgeHourlyCheck: in a native-writes state, a changed .source-commit seen by the hourly
// check turns the store to reads only for the rest of the run (bridge_conflict python_commit),
// the published snapshot is kept, and a later valid check does not turn it back (brief 3.8,
// REQ-RM-1285).
func TestBridgeHourlyCheck(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	f := newBridgeFacts(bridgemode.WriterNative)
	s := b.openBridge(f, false)
	if _, err := update(s, "api", set("web.port", "8081")); err != nil {
		t.Fatal(err)
	}
	f.set(func(x *bridgemode.Facts) { x.SourceCommit = "new" })
	b.clock.Advance(BridgeCheckPeriod)
	b.waitKind("bridge_conflict:python_commit")
	if _, err := update(s, "api", set("web.port", "8082")); codeOf(err) != "bridge_state_invalid" {
		t.Fatalf("save after the conflict: %v", err)
	}
	if get(t, s, "web.port") != "8081" {
		t.Fatal("snapshot not kept")
	}
	f.set(func(x *bridgemode.Facts) { x.SourceCommit = "abc" })
	s.CheckBridge()
	if s.Mode().Writes {
		t.Fatal("went back to writing in the same run")
	}
}

// TestDerivedAdminHash: in a Python-writes state, a file with the plain admin password and no
// hash gives S-01 a hash that verifies the plain password, in memory only; nothing is written;
// the plain value never leaves the store; a changed plain line re-derives (O-F04-183).
func TestDerivedAdminHash(t *testing.T) {
	b := newPendBed(t)
	const plain, next = "Old-Admin-Example-1", "New-Admin-Example-2"
	text := "[web]\nport = 8080\nadmin_password = " + plain + "\n"
	b.write(text)
	s := b.openBridge(newBridgeFacts(bridgemode.WriterPython), false)
	h := s.Snapshot().Secret(keyAdminHash).Reveal()
	if ok, err := pwhash.Verify(plain, h); !ok || err != nil {
		t.Fatalf("derived hash does not verify: %v", err)
	}
	if b.read() != text {
		t.Fatal("the derived hash was written")
	}
	if strings.Contains(string(mustJSON(t, s.Status())), plain) || s.Snapshot().Secret("web.admin_password").Reveal() == plain {
		t.Fatal("the plain value left the store")
	}
	replaceFile(t, b.bed, strings.Replace(text, plain, next, 1), 0o600)
	s.Reload()
	if ok, _ := pwhash.Verify(next, s.Snapshot().Secret(keyAdminHash).Reveal()); !ok {
		t.Fatal("a changed plain line was not re-derived")
	}
	nat := newPendBed(t)
	nat.write(text)
	if s2 := nat.openBridge(newBridgeFacts(bridgemode.WriterNative), false); s2.Snapshot().Secret(keyAdminHash).IsSet() {
		t.Fatal("a hash was derived outside the Python-writes state")
	}
}
