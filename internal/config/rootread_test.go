package config

import (
	"context"
	"strings"
	"sync"
	"testing"

	"nmb/internal/config/bridgemode"
)

// fakeRootRead serves bridge-config-read.
type fakeRootRead struct {
	mu    sync.Mutex
	text  []byte
	id    string
	froms []string
}

func (f *fakeRootRead) read(_ context.Context, from string) (BridgeText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.froms = append(f.froms, from)
	if from != "" && from == f.id {
		return BridgeText{Unchanged: true}, nil
	}
	return BridgeText{Text: f.text, Identity: f.id}, nil
}

func (f *fakeRootRead) set(text, id string) {
	f.mu.Lock()
	f.text, f.id = []byte(text), id
	f.mu.Unlock()
}

// TestPythonWritesReadThroughRoot: in a Python-writes state the store never opens
// CONFIG/nmb.conf; it reads through bridge-config-read, polls with if_changed_from, validates the
// bytes (a non-UTF-8 text keeps the values with status unreadable), and a cut file (fewer keys)
// is published only when seen again (brief 3.8; F-04d 4.10.4; O-F04-248).
func TestPythonWritesReadThroughRoot(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 1111\n")
	root := &fakeRootRead{}
	root.set("[web]\nport = 8080\n\n[iperf]\nduration = 17\n", "id1")
	rec := writeOps{newOrderOps()}
	opts := b.options()
	opts.Ops, opts.Bridge, opts.BridgeRead = rec, newBridgeFacts(bridgemode.WriterPython).get, root.read
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if get(t, s, "web.port") != "8080" {
		t.Fatalf("port %s: not read through the root", get(t, s, "web.port"))
	}
	s.Reload()
	if root.froms[len(root.froms)-1] != "id1" {
		t.Fatalf("if_changed_from %v", root.froms)
	}
	root.set("[web]\nport = 8081\n\n[iperf]\nduration = 17\n", "id2")
	if s.Reload(); get(t, s, "web.port") != "8081" {
		t.Fatal("a change was not published")
	}
	root.set("[web]\nport = 8082\n", "id3")
	if s.Reload(); get(t, s, "web.port") != "8081" {
		t.Fatal("a cut text was published at once")
	}
	if s.Reload(); get(t, s, "web.port") != "8082" {
		t.Fatal("a text with fewer keys seen twice was not published")
	}
	root.set("[web]\nport = \xff\n", "id4")
	if s.Reload(); get(t, s, "web.port") != "8082" {
		t.Fatal("non-UTF-8 bytes were published")
	}
	if state, reason := s.Snapshot().State(); state != StateUnreadable || reason != string(reasonOutsideInput) {
		t.Fatalf("state %s %s", state, reason)
	}
	checkRootOnly(t, b, rec, root)
}

// checkRootOnly: the Python-writes store never opened nmb.conf, and a native-writes store with
// the same root reader reads the file itself.
func checkRootOnly(t *testing.T, b *pendBed, rec writeOps, root *fakeRootRead) {
	t.Helper()
	for _, e := range rec.entries() {
		if strings.Contains(e, " "+FileName) && !strings.Contains(e, ".lock") {
			t.Fatalf("the store touched nmb.conf: %s", e)
		}
	}
	readOpens := rec.opened(FileName)
	if readOpens != 0 {
		t.Fatalf("nmb.conf opened %d times", readOpens)
	}
	nat := b.options()
	nat.Bridge, nat.BridgeRead = newBridgeFacts(bridgemode.WriterNative).get, root.read
	s2, err := Open(nat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	if get(t, s2, "web.port") != "1111" {
		t.Fatal("a native-writes store read through the root")
	}
}

// TestWatchFewerKeysRetried: an outside file with fewer key lines than the published one is
// published only when the same file is seen at the next poll (brief 3.2, 3.10.4, T-32).
func TestWatchFewerKeysRetried(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n\n[iperf]\nduration = 17\n")
	s := b.openWith(false)
	replaceFile(t, b.bed, "[web]\nport = 8081\n", 0o600)
	if s.Reload(); get(t, s, "web.port") != "8080" {
		t.Fatal("fewer keys published at the first poll")
	}
	if s.Reload(); get(t, s, "web.port") != "8081" {
		t.Fatal("fewer keys seen twice not published")
	}
	replaceFile(t, b.bed, "[web]\nport = 8082\n\n[iperf]\nduration = 18\n", 0o600)
	if s.Reload(); get(t, s, "web.port") != "8082" {
		t.Fatal("as many keys not published at once")
	}
}
