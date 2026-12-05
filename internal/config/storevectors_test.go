package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/bridgemode"
	"nmb/internal/config/value"
	"nmb/internal/statefile"
)

// The store runner of spec/vectors/config (brief 6.1): every vector of op open, type, save,
// takeover, import, revert, migrate, bridge, watch, identity and pyread runs against the real
// store (or, for bridge and identity, the store's decision functions); op load runs in
// vectors_test.go and op mask/edited/pymask in internal/config/mask.

type storeVector struct {
	ID     string          `json:"id"`
	Input  json.RawMessage `json:"input"`
	Expect struct {
		Output json.RawMessage `json:"output"`
		Error  *struct {
			Code   string          `json:"code"`
			Params json.RawMessage `json:"params"`
		} `json:"error"`
	} `json:"expect"`
}

// wantError is the expected error code ("" when the vector expects success).
func (v storeVector) wantError() string {
	if v.Expect.Error == nil {
		return ""
	}
	return v.Expect.Error.Code
}

// output decodes the expected output, if any.
func (v storeVector) output(t *testing.T, out any) {
	t.Helper()
	if len(v.Expect.Output) > 0 {
		decodeTo(t, v.Expect.Output, out)
	}
}

// vecWarning is a warning or refusal of a vector: code and key.
type vecWarning struct {
	Code     string         `json:"code"`
	Key      string         `json:"key"`
	Severity string         `json:"severity"`
	Details  map[string]any `json:"details"`
}

func sameIssues(got []Issue, want []vecWarning) bool {
	if len(got) != len(want) {
		return false
	}
	for _, w := range want {
		if !slices.ContainsFunc(got, func(is Issue) bool { return is.Code == w.Code && is.Key == w.Key }) {
			return false
		}
	}
	return true
}

// bridgeIn is the bridge state a save vector runs in.
type bridgeIn struct {
	PythonReader bool   `json:"python_reader"`
	StateID      string `json:"state_id"`
	Writer       string `json:"writer"`
}

// factsFor makes the facts of a valid state with the given writer and Python reader.
func (bi bridgeIn) factsFor() func() bridgemode.Facts {
	return func() bridgemode.Facts {
		return bridgemode.Facts{
			Table: bridgemode.Table{States: map[string]bridgemode.State{bi.StateID: {Version: "1", Components: map[string]string{}}}},
			State: &bridgemode.StateFile{StateID: bi.StateID, BridgeVersion: "1", Components: map[string]string{},
				NmbConfWriter: bi.Writer, NativeVersion: "v", PythonCommit: "c", PythonReader: bi.PythonReader},
			UnitsKnown: true, OwnVersion: "v", SourceCommit: "c"}
	}
}

// storeVectors returns every vector of op, by file.
func storeVectors(t *testing.T, op string) []storeVector {
	t.Helper()
	fsys := os.DirFS("../../spec/vectors/config")
	var out []storeVector
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".json" {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var f struct {
			Op      string        `json:"op"`
			Vectors []storeVector `json:"vectors"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			return err
		}
		if f.Op == op {
			out = append(out, f.Vectors...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("no vectors of op %s", op)
	}
	return out
}

func decodeTo(t *testing.T, raw json.RawMessage, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("vector shape: %v", err)
	}
}

type vecChange struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

func toChanges(cs []vecChange) []Change {
	out := make([]Change, 0, len(cs))
	for _, c := range cs {
		out = append(out, Change{Key: c.Key, Op: Op(c.Op), Value: c.Value})
	}
	return out
}

// fileOut is the part of an expectation about the file and the values.
type fileOut struct {
	File         *string           `json:"file"`
	FileContains []string          `json:"file_contains"`
	Values       map[string]string `json:"values"`
	Issues       []vecIssue        `json:"issues"`
}

func (o fileOut) check(t *testing.T, id string, b *bed, s *Store) {
	t.Helper()
	text := b.read()
	if o.File != nil && text != *o.File {
		t.Errorf("%s: file\n got %q\nwant %q", id, text, *o.File)
	}
	for _, c := range o.FileContains {
		if !strings.Contains(text, c) {
			t.Errorf("%s: file %q lacks %q", id, text, c)
		}
	}
	for k, want := range o.Values {
		if got, _ := s.Snapshot().Get(k); got != want {
			t.Errorf("%s: %s = %q, want %q", id, k, got, want)
		}
	}
	for _, wi := range o.Issues {
		if !hasIssue(s.Snapshot().Issues(), wi.Key, wi.Code, wi.Line, wi.Severity) {
			t.Errorf("%s: missing issue %s %s in %+v", id, wi.Key, wi.Code, s.Snapshot().Issues())
		}
	}
}

// failRename fails every rename: a save that cannot put its file in place.
type failRename struct{ statefile.Ops }

func (failRename) Renameat(int, string, string) error { return syscall.EIO }

// TestStoreVectorsSave runs op save through Writer.Update.
func TestStoreVectorsSave(t *testing.T) {
	for _, v := range storeVectors(t, "save") {
		var in saveIn
		var out saveOut
		decodeTo(t, v.Input, &in)
		v.output(t, &out)
		b := newBed(t)
		b.write(in.File)
		opts := b.options()
		opts.Version = in.VersionText
		if in.Fail == "rename" {
			opts.Ops = failRename{statefile.SystemOps()}
		}
		if in.Bridge != nil {
			opts.Bridge = in.Bridge.factsFor()
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		if in.Groups == "none" {
			s.groups = func() ([]int, error) { return nil, nil } // the folder's group is none of the store's
		}
		res, err := s.Writer(in.Channel).Update(t.Context(), toChanges(in.Changes))
		if got := codeOf(err); got != v.wantError() {
			t.Errorf("%s: error %q (%v), want %q", v.ID, got, err, v.wantError())
		}
		if v.wantError() != "" && out.File == nil {
			out.File = &in.File // a refusal writes nothing
		}
		saved := slices.DeleteFunc(slices.Clone(res.Changed), func(k string) bool { return k == "speedtest.user_agent_mode" })
		if out.SavedKeys != nil && !slices.Equal(sortedCopy(saved), sortedCopy(out.SavedKeys)) {
			t.Errorf("%s: saved %v, want %v", v.ID, saved, out.SavedKeys)
		}
		if out.Warnings != nil && !sameIssues(res.Warnings, out.Warnings) {
			t.Errorf("%s: warnings %+v, want %+v", v.ID, res.Warnings, out.Warnings)
		}
		out.check(t, v.ID, b, s)
		if out.Folder != nil {
			names := dirNames(t, b.confDir)
			if !slices.Equal(names, out.Folder) {
				t.Errorf("%s: CONFIG holds %v, want %v", v.ID, names, out.Folder)
			}
		}
		_ = s.Close()
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// TestStoreVectorsOpen runs op open: an nmb.conf the reading rules refuse.
func TestStoreVectorsOpen(t *testing.T) {
	for _, v := range storeVectors(t, "open") {
		var in struct {
			File  string `json:"file"`
			Form  string `json:"form"`
			Reset bool   `json:"reset"`
		}
		var out struct {
			State      string            `json:"state"`
			Reason     string            `json:"reason"`
			Values     map[string]string `json:"values"`
			SaveError  string            `json:"save_error"`
			AfterReset string            `json:"after_reset"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		b := newBed(t)
		plantForm(t, b, in.File, in.Form)
		s := b.open()
		state, reason := s.Snapshot().State()
		if string(state) != out.State || reason != out.Reason {
			t.Errorf("%s: %s (%s), want %s (%s)", v.ID, state, reason, out.State, out.Reason)
		}
		for k, want := range out.Values {
			if got, _ := s.Snapshot().Get(k); got != want {
				t.Errorf("%s: %s = %q, want %q", v.ID, k, got, want)
			}
		}
		if _, err := update(s, "api", set("iperf.duration", "20")); codeOf(err) != out.SaveError {
			t.Errorf("%s: save %v, want %s", v.ID, err, out.SaveError)
		}
		if in.Reset {
			if _, err := s.Reset(t.Context(), nil); err != nil {
				t.Errorf("%s: Reset: %v", v.ID, err)
			}
			if st, _ := s.Snapshot().State(); string(st) != out.AfterReset {
				t.Errorf("%s: after Reset %s, want %s", v.ID, st, out.AfterReset)
			}
		}
	}
}

// plantForm puts text at nmb.conf in the given unreadable form.
func plantForm(t *testing.T, b *bed, text, form string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "elsewhere.conf")
	switch form {
	case "symlink":
		if err := os.WriteFile(other, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, b.file()); err != nil {
			t.Fatal(err)
		}
	case "two-links":
		b.write(text)
		if err := os.Link(b.file(), filepath.Join(b.confDir, "second")); err != nil {
			t.Fatal(err)
		}
	case "fifo":
		if err := syscall.Mkfifo(b.file(), 0o600); err != nil {
			t.Fatal(err)
		}
	case "missing":
	case "oversize":
		b.write(text + "#" + strings.Repeat("x", MaxFileBytes) + "\n")
	default:
		t.Fatalf("unknown form %q", form)
	}
}

// TestStoreVectorsType runs op type through the value checks.
func TestStoreVectorsType(t *testing.T) {
	for _, v := range storeVectors(t, "type") {
		var in struct{ Key, Text string }
		var out struct {
			Text  *string  `json:"text"`
			Codes []string `json:"codes"`
		}
		decodeTo(t, v.Input, &in)
		decodeTo(t, v.Expect.Output, &out)
		k, ok := newBed(t).tab.Lookup(in.Key)
		if !ok {
			t.Fatalf("%s: unknown key", v.ID)
		}
		r := value.Check(k, in.Text)
		var codes []string
		for _, p := range r.Problems {
			codes = append(codes, p.Code)
		}
		if !slices.Equal(codes, out.Codes) || (out.Text != nil && (!r.OK || r.Text != *out.Text)) {
			t.Errorf("%s: %+v, want %v %v", v.ID, r, out.Codes, out.Text)
		}
	}
}

// TestStoreVectorsImport runs op import through Store.Import.
func TestStoreVectorsImport(t *testing.T) {
	for _, v := range storeVectors(t, "import") {
		var in importIn
		var out importOut
		decodeTo(t, v.Input, &in)
		v.output(t, &out)
		b := newBed(t)
		b.write(in.Current)
		s := b.open()
		text := in.Text
		if in.TextRepeat != nil {
			text = strings.Repeat(in.TextRepeat.Text, in.TextRepeat.Count)
		}
		id := ""
		if in.RestoreID == "valid" {
			id, _ = s.BeginRestore("owner")
		}
		res, err := s.Import(t.Context(), in.Mode, in.Channel, []byte(text), id)
		got := codeOf(err)
		if errors.Is(err, ErrRestoreID) {
			got = "restore_id"
		}
		if got != v.wantError() {
			t.Errorf("%s: error %q (%v), want %q", v.ID, got, err, v.wantError())
		}
		if v.wantError() != "" && out.File == nil {
			out.File = &in.Current
		}
		if out.Changed != nil && !slices.Equal(sortedCopy(nonNil(res.Changed)), sortedCopy(out.Changed)) {
			t.Errorf("%s: changed %v, want %v", v.ID, res.Changed, out.Changed)
		}
		if out.Refused != nil && !sameIssues(res.Refused, out.Refused) {
			t.Errorf("%s: refused %v, want %v", v.ID, refusedCodes(res), out.Refused)
		}
		if out.Kept != nil && !slices.Equal(nonNil(res.Kept), out.Kept) {
			t.Errorf("%s: kept %v, want %v", v.ID, res.Kept, out.Kept)
		}
		out.check(t, v.ID, b, s)
		_ = s.Close()
	}
}

func sortedCopy(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestStoreVectorsRevert runs op revert: a timed change expired, or Revert of the first version.
func TestStoreVectorsRevert(t *testing.T) {
	for _, v := range storeVectors(t, "revert") {
		var in struct {
			File     string          `json:"file"`
			Timed    *vecChange      `json:"timed"`
			Changes  []vecChange     `json:"changes"`
			Expire   bool            `json:"expire"`
			Whole    bool            `json:"whole"`
			Pending  json.RawMessage `json:"pending"`
			Reason   string          `json:"reason"`
			Versions []struct {
				Name string `json:"name"`
				Text string `json:"text"`
			} `json:"versions"`
		}
		var out struct {
			fileOut
			Channel  string       `json:"channel"`
			Warnings []vecWarning `json:"warnings"`
		}
		decodeTo(t, v.Input, &in)
		v.output(t, &out)
		b := newPendBed(t)
		b.write(in.File)
		if in.Pending != nil {
			runPendingVector(t, v.ID, b, in.Pending, in.Versions, out.fileOut, out.Channel)
			continue
		}
		s := b.openWith(false)
		if in.Timed != nil {
			timed(t, s, in.Timed.Key, in.Timed.Value, time.Minute)
		}
		if len(in.Changes) > 0 {
			if _, err := s.Writer("api").Update(t.Context(), toChanges(in.Changes)); err != nil {
				t.Fatalf("%s: %v", v.ID, err)
			}
		}
		if in.Expire {
			b.clock.Advance(time.Minute)
			b.waitKind("config_reverted")
		}
		if in.Whole {
			vs, _ := s.Versions()
			if _, err := s.Revert(t.Context(), vs[0]); err != nil {
				t.Fatalf("%s: %v", v.ID, err)
			}
		}
		out.check(t, v.ID, b.bed, s)
		_ = s.Close()
	}
}
