package config

import (
	"errors"
	"strings"
	"testing"

	"nmb/internal/config/bridgemode"
	"nmb/internal/identity"
)

// fakeIDFiles is an in-memory identity.Files.
type fakeIDFiles struct {
	native, python identity.Read
	written        []string
	failWrite      bool
}

func (f *fakeIDFiles) ReadNative() identity.Read { return f.native }
func (f *fakeIDFiles) ReadPython() identity.Read { return f.python }
func (f *fakeIDFiles) WriteNative(id string) error {
	if f.failWrite {
		return errors.New("write failed")
	}
	f.written = append(f.written, id)
	f.native = identity.Read{State: identity.Present, Data: []byte(id + "\n")}
	return nil
}

func absent() identity.Read { return identity.Read{State: identity.Absent} }

// TestBoxUIDAtOpen: the store runs the box id step at Open in every mode with its own facts:
// a native box makes and writes an id (box_uid_created); a Python-writes state uses Python's id
// without writing; reading only without an id waits; a Python collector leaves the id to
// Python; an unreadable native file gives no id (brief 3.5, C01-R07, K2; REQ-RE-0169).
func TestBoxUIDAtOpen(t *testing.T) {
	type tc struct {
		name       string
		files      *fakeIDFiles
		facts      *bridgeFacts
		wantStatus string
		wantWrite  bool
		wantEvent  string
	}
	pyID := identity.Read{State: identity.Present, Data: []byte("nmb-abcd-efgh-jkmn\n")}
	pyCollector := newBridgeFacts(bridgemode.WriterNative)
	pyCollector.set(func(f *bridgemode.Facts) { f.State.Components = map[string]string{"web": "python"} })
	natCollector := newBridgeFacts(bridgemode.WriterPython)
	natCollector.set(func(f *bridgemode.Facts) {
		f.Table.States["s2"] = bridgemode.State{Version: "3", Components: map[string]string{"collector": "native"}, Units: []string{"nmb-x.service"}}
		f.State.Components = map[string]string{"collector": "native"}
	})
	cases := []tc{
		{"native box", &fakeIDFiles{native: absent(), python: absent()}, nil, identity.StatusCreated, true, identity.EventCreated},
		{"python writes, python id", &fakeIDFiles{native: absent(), python: pyID}, newBridgeFacts(bridgemode.WriterPython), identity.StatusPythonFile, false, ""},
		{"reads only, no id", &fakeIDFiles{native: absent(), python: absent()}, natCollector, identity.StatusWaiting, false, ""},
		{"python collector", &fakeIDFiles{native: absent(), python: absent()}, pyCollector, identity.StatusPythonSide, false, ""},
		{"native unreadable", &fakeIDFiles{native: identity.Read{State: identity.Unreadable, Reason: "symlink"}, python: pyID}, nil,
			identity.StatusUnreadable, false, identity.EventUnreadable},
	}
	for _, c := range cases {
		b := newPendBed(t)
		b.write("[web]\nport = 8080\n")
		opts := b.options()
		opts.Identity = c.files
		var kinds []string
		opts.Events = func(e Event) { kinds = append(kinds, e.Kind) }
		if c.facts != nil {
			opts.Bridge = c.facts.get
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		id, status := s.BoxID()
		if status != c.wantStatus || (len(c.files.written) > 0) != c.wantWrite || s.Status().BoxUID != status {
			t.Errorf("%s: id %q status %s written %v", c.name, id, status, c.files.written)
		}
		if c.wantEvent != "" && !strings.Contains(strings.Join(kinds, ","), c.wantEvent) {
			t.Errorf("%s: events %v", c.name, kinds)
		}
		_ = s.Close()
	}
}
