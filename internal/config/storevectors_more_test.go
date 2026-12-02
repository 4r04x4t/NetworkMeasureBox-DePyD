package config

import (
	"context"
	"encoding/json"
	"io/fs"
	"nmb/internal/pwhash"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"nmb/internal/config/bridgemode"
	"nmb/internal/config/ini"
	"nmb/internal/identity"
)

// TestStoreVectorsBridge runs op bridge through bridgemode.Decide.
func TestStoreVectorsBridge(t *testing.T) {
	for _, v := range storeVectors(t, "bridge") {
		var in bridgeVecIn
		var out bridgeVecOut
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		f := bridgemode.Facts{Table: bridgemode.Table{States: map[string]bridgemode.State{}, PythonUnits: in.Table.PythonUnits},
			StateErr: in.StateError, Units: map[string]bridgemode.Unit{}, UnitsKnown: in.UnitsKnown,
			OwnVersion: in.OwnVersion, SourceCommit: in.SourceCommit}
		for id, st := range in.Table.States {
			f.Table.States[id] = bridgemode.State{Version: st.Version, Components: st.Components, Units: st.Units}
		}
		for u, st := range in.Units {
			f.Units[u] = bridgemode.Unit{Present: st.Present, Masked: st.Masked, Active: st.Active}
		}
		if in.State != nil {
			f.State = &bridgemode.StateFile{StateID: in.State.StateID, BridgeVersion: in.State.BridgeVersion,
				Components: in.State.Components, NmbConfWriter: in.State.NmbConfWriter,
				NativeVersion: in.State.NativeVersion, PythonCommit: in.State.PythonCommit}
		}
		m := bridgemode.Decide(f)
		if m.Writes != out.Writes || m.Code != out.Code || m.Conflict != out.Conflict || m.StateID != out.StateID || m.TakeLock != out.TakeLock {
			t.Errorf("%s: %+v, want %+v", v.ID, m, out)
		}
	}
}

// TestStoreVectorsWatch runs op watch: writes in place, a poll after each.
func TestStoreVectorsWatch(t *testing.T) {
	for _, v := range storeVectors(t, "watch") {
		var in struct {
			File    string   `json:"file"`
			Inplace []string `json:"inplace"`
		}
		var out struct {
			Published []string `json:"published"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		s := b.open()
		var got []string
		for _, text := range in.Inplace {
			writeInPlace(t, b.file(), text)
			s.Reload()
			got = append(got, get(t, s, "web.port"))
		}
		s.Reload()
		got = append(got, get(t, s, "web.port"))
		if !slices.Equal(got, out.Published) {
			t.Errorf("%s: published %v, want %v", v.ID, got, out.Published)
		}
	}
}

func writeInPlace(t *testing.T, name, text string) {
	t.Helper()
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0) // #nosec G304 -- the test bed's own file
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestStoreVectorsIdentity runs op identity through the store's box id step at Open.
func TestStoreVectorsIdentity(t *testing.T) {
	type file struct {
		State  string `json:"state"`
		Text   string `json:"text"`
		Reason string `json:"reason"`
	}
	read := func(f file) identity.Read {
		switch f.State {
		case "present":
			return identity.Read{State: identity.Present, Data: []byte(f.Text)}
		case "unreadable":
			return identity.Read{State: identity.Unreadable, Reason: f.Reason}
		}
		return identity.Read{State: identity.Absent}
	}
	for _, v := range storeVectors(t, "identity") {
		var in struct {
			Native          file `json:"native"`
			Python          file `json:"python"`
			Writes          bool `json:"writes"`
			CollectorNative bool `json:"collector_native"`
		}
		var out struct {
			Status  string  `json:"status"`
			ID      *string `json:"id"`
			Written bool    `json:"written"`
			Event   string  `json:"event"`
			Reason  string  `json:"reason"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		files := &fakeIDFiles{native: read(in.Native), python: read(in.Python)}
		r := identity.Resolve(files, identity.Facts{Writes: in.Writes, CollectorNative: in.CollectorNative}, randReader{})
		if r.Status != out.Status || (out.ID != nil && r.ID != *out.ID) || (len(files.written) > 0) != out.Written {
			t.Errorf("%s: %+v written %v", v.ID, r, files.written)
		}
		if out.Event != "" && !slices.ContainsFunc(r.Events, func(e identity.Event) bool { return e.Kind == out.Event && e.Reason == out.Reason }) {
			t.Errorf("%s: events %+v", v.ID, r.Events)
		}
	}
}

// randReader is a fixed byte source for generated ids in vectors.
type randReader struct{}

func (randReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(i * 7)
	}
	return len(p), nil
}

// TestStoreVectorsPyread: the files the save vectors expect read the same in Python's strict
// parser (golden) and in the store's reader (O-F04-016).
func TestStoreVectorsPyread(t *testing.T) {
	for _, v := range storeVectors(t, "pyread") {
		var in struct {
			File string `json:"file"`
		}
		var out struct {
			Map map[string]map[string]string `json:"map"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		d := ini.Parse([]byte(in.File))
		got := map[string]map[string]string{}
		for _, sec := range d.Sections() {
			got[sec] = map[string]string{}
			for _, o := range d.Options(sec) {
				got[sec][o.Key] = o.Value
			}
		}
		if len(d.Issues()) != 0 || len(got) != len(out.Map) {
			t.Errorf("%s: reader %v (issues %v), Python %v", v.ID, got, d.Issues(), out.Map)
			continue
		}
		for sec, kv := range out.Map {
			if !mapsEqual(got[sec], kv) {
				t.Errorf("%s: [%s] reader %v, Python %v", v.ID, sec, got[sec], kv)
			}
		}
	}
}

// runPendingVector: kept versions and a pending record left by an earlier run; the start-up
// step reverts the pending keys from the version (channel revert, no writer check, O-F04-001).
func runPendingVector(t *testing.T, id string, b *pendBed, pending json.RawMessage, versions []struct {
	Name string `json:"name"`
	Text string `json:"text"`
}, out fileOut, channel string) {
	t.Helper()
	for _, ver := range versions {
		if err := os.WriteFile(filepath.Join(b.verDir, ver.Name), []byte(ver.Text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var rec map[string]any
	if err := json.Unmarshal(pending, &rec); err != nil {
		t.Fatal(err)
	}
	full := map[string]any{"format": 1, "boot": "", "started_ts": 1, "deadline_s": 60}
	for k, v := range rec {
		full[k] = v
	}
	data, _ := json.Marshal(full)
	if err := os.WriteFile(filepath.Join(b.pendDir, PendingName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	var got []Event
	opts := b.options()
	opts.PendingDir, opts.PendingRule, opts.Startup = b.pendDir, b.options().ConfigRule, true
	opts.Events = func(e Event) { got = append(got, e) }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	out.check(t, id, b.bed, s)
	if channel != "" && !slices.ContainsFunc(got, func(e Event) bool { return e.Kind == "config_saved" && e.Channel == channel }) {
		t.Errorf("%s: no save through channel %s in %+v", id, channel, got)
	}
}

// TestEveryVectorOpHasRunner: every op of spec/vectors/config has a runner: here (load, open,
// type, save, takeover, import, revert, migrate, bridge, watch, identity, pyread), in
// internal/config/mask (mask, edited, pymask) or in internal/config/schema (schema).
func TestEveryVectorOpHasRunner(t *testing.T) {
	runners := []string{"load", "open", "type", "save", "takeover", "import", "revert", "migrate", "bridge", "watch", "status", "restore", "switches", "versions", "arch", "sync",
		"identity", "pyread", "mask", "edited", "pymask", "schema"}
	fsys := os.DirFS("../../spec/vectors/config")
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".json" {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var f struct {
			Op string `json:"op"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			return err
		}
		if !slices.Contains(runners, f.Op) {
			t.Errorf("%s: op %q has no runner", p, f.Op)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// saveIn is a vector shape.
type saveIn struct {
	File        string      `json:"file"`
	Channel     string      `json:"channel"`
	Changes     []vecChange `json:"changes"`
	Fail        string      `json:"fail"`
	Bridge      *bridgeIn   `json:"bridge"`
	VersionText string      `json:"version_text"`
	Groups      string      `json:"groups"`
}

// saveOut is a vector shape.
type saveOut struct {
	fileOut
	Folder    []string     `json:"folder"`
	SavedKeys []string     `json:"saved_keys"`
	Warnings  []vecWarning `json:"warnings"`
}

// importIn is a vector shape.
type importIn struct {
	Current    string `json:"current"`
	Channel    string `json:"channel"`
	Mode       string `json:"mode"`
	Text       string `json:"text"`
	RestoreID  string `json:"restore_id"`
	TextRepeat *struct {
		Text  string `json:"text"`
		Count int    `json:"count"`
	} `json:"text_repeat"`
}

// importOut is a vector shape.
type importOut struct {
	fileOut
	Changed []string     `json:"changed"`
	Refused []vecWarning `json:"refused"`
	Kept    []string     `json:"kept"`
}

// bridgeVecIn is a vector shape.
type bridgeVecIn struct {
	Table struct {
		States map[string]struct {
			Version    string            `json:"version"`
			Components map[string]string `json:"components"`
			Units      []string          `json:"units"`
		} `json:"states"`
		PythonUnits []string `json:"python_units"`
	} `json:"table"`
	State *struct {
		StateID       string            `json:"state_id"`
		BridgeVersion string            `json:"bridge_version"`
		Components    map[string]string `json:"components"`
		NmbConfWriter string            `json:"nmb_conf_writer"`
		NativeVersion string            `json:"native_version"`
		PythonCommit  string            `json:"python_commit"`
	} `json:"state"`
	StateError bool `json:"state_error"`
	Units      map[string]struct {
		Present, Masked, Active bool
	} `json:"units"`
	UnitsKnown   bool   `json:"units_known"`
	OwnVersion   string `json:"own_version"`
	SourceCommit string `json:"source_commit"`
}

// bridgeVecOut is a vector shape.
type bridgeVecOut struct {
	Writes   bool   `json:"writes"`
	Code     string `json:"code"`
	Conflict string `json:"conflict"`
	StateID  string `json:"state_id"`
	TakeLock bool   `json:"take_lock"`
}

// migrateIn and migrateOut are the shapes of op migrate.
type migrateIn struct {
	File   string    `json:"file"`
	Mode   string    `json:"mode"`
	Bridge *bridgeIn `json:"bridge"`
	Trust  *struct {
		Owner  bool            `json:"owner"`
		Answer json.RawMessage `json:"answer"`
	} `json:"trust"`
}

type migrateOut struct {
	fileOut
	ContractUnconfirmed *bool  `json:"contract_unconfirmed"`
	HashVerifies        string `json:"hash_verifies"`
	Versions            *int   `json:"versions"`
	SaveError           string `json:"save_error"`
}

// TestStoreVectorsMigrate runs op migrate: the start-up step of a writing store.
func TestStoreVectorsMigrate(t *testing.T) {
	for _, v := range storeVectors(t, "migrate") {
		var in migrateIn
		var out migrateOut
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		b.write(in.File)
		if in.Mode == "0640" {
			// #nosec G302 -- the mode P-13's handover gives nmb.conf (F-04a 3.11.1)
			if err := os.Chmod(b.file(), 0o640); err != nil {
				t.Fatal(err)
			}
		}
		s, err := Open(migrateOptions(b, in))
		if err != nil {
			t.Fatal(err)
		}
		checkMigrate(t, v.ID, b, s, in, out)
		_ = s.Close()
	}
}

func migrateOptions(b *bed, in migrateIn) Options {
	opts := b.options()
	opts.Startup = true
	if in.Bridge != nil {
		opts.Bridge = in.Bridge.factsFor()
	}
	if in.Trust != nil {
		opts.Trust = TrustSource{
			Call:       func(context.Context) ([]byte, bool, error) { return in.Trust.Answer, in.Trust.Owner, nil },
			KnownState: func(string) bool { return true },
		}
	}
	return opts
}

func checkMigrate(t *testing.T, id string, b *bed, s *Store, in migrateIn, out migrateOut) {
	t.Helper()
	out.check(t, id, b, s)
	if out.ContractUnconfirmed != nil && s.Snapshot().ContractUnconfirmed() != *out.ContractUnconfirmed {
		t.Errorf("%s: contract unconfirmed %v", id, s.Snapshot().ContractUnconfirmed())
	}
	if vs, _ := s.Versions(); out.Versions != nil && len(vs) != *out.Versions {
		t.Errorf("%s: versions %v", id, vs)
	}
	if out.SaveError != "" {
		if _, err := update(s, "api", set("iperf.duration", "20")); codeOf(err) != out.SaveError {
			t.Errorf("%s: save %v, want %s", id, err, out.SaveError)
		}
		if b.read() != in.File {
			t.Errorf("%s: a refused save wrote", id)
		}
	}
	if out.HashVerifies != "" {
		if ok, _ := pwhash.Verify(out.HashVerifies, s.Snapshot().Secret(keyAdminHash).Reveal()); !ok {
			t.Errorf("%s: the hash does not verify", id)
		}
	}
}

// TestStoreVectorsTakeover runs op takeover: API changes, then an edited boot copy.
func TestStoreVectorsTakeover(t *testing.T) {
	for _, v := range storeVectors(t, "takeover") {
		var in struct {
			File        string      `json:"file"`
			API         []vecChange `json:"api"`
			Copy        string      `json:"copy"`
			LastWritten string      `json:"last_written"`
			Edited      *bool       `json:"edited"`
			IniIgnored  bool        `json:"ini_ignored"`
		}
		var out struct {
			fileOut
			IniIgnored bool         `json:"boot_copy_ini_ignored"`
			Changed    []string     `json:"changed"`
			Kept       []string     `json:"kept"`
			Refused    []vecWarning `json:"refused"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		edited := in.Edited == nil || *in.Edited
		b := newBed(t)
		b.write(in.File)
		opts := b.options()
		opts.BootCopy = func(context.Context) (BootCopyAnswer, error) {
			return BootCopyAnswer{Edited: edited, Text: []byte(in.Copy), LastWritten: []byte(in.LastWritten), IniIgnored: in.IniIgnored}, nil
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Writer("api").Update(t.Context(), toChanges(in.API)); err != nil {
			t.Fatal(err)
		}
		res, err := s.TakeOverBootCopy(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		checkImportResult(t, v.ID, res, out.Changed, out.Kept, out.Refused)
		if s.Status().BootCopyIniIgnored != out.IniIgnored {
			t.Errorf("%s: boot_copy_ini_ignored %v", v.ID, s.Status().BootCopyIniIgnored)
		}
		out.check(t, v.ID, b, s)
		_ = s.Close()
	}
}

// checkImportResult compares the changed, kept and refused keys a vector names.
func checkImportResult(t *testing.T, id string, res ImportResult, changed, kept []string, refused []vecWarning) {
	t.Helper()
	if changed != nil && !slices.Equal(nonNil(res.Changed), changed) {
		t.Errorf("%s: changed %v, want %v", id, res.Changed, changed)
	}
	if kept != nil && !slices.Equal(res.Kept, kept) {
		t.Errorf("%s: kept %v, want %v", id, res.Kept, kept)
	}
	if refused != nil && !sameIssues(res.Refused, refused) {
		t.Errorf("%s: refused %+v, want %+v", id, res.Refused, refused)
	}
}
