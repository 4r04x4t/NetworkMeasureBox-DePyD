package statefile

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type cooldown struct {
	Format string  `json:"format"`
	Until  float64 `json:"until"`
}

// T-FILE-2 (F-04c section 6) and T-C03-45: a strict read refuses an oversized file (over the
// row's max_bytes), a file of another owner, an entry that is not a regular file and broken
// JSON; each is "absent" with its reason, and the reader's value is left as it was.
func TestStrictReadRefuses(t *testing.T) {
	f := newFixture(t)
	r := fileRule()
	r.MaxBytes = 80
	cases := map[string]struct {
		content string
		want    Reason
	}{
		"oversized":      {`{"format":"x","until":1}` + strings.Repeat(" ", 64), ReasonOversized},
		"truncated":      {`{"format":"x","until":`, ReasonBadJSON},
		"trailing":       {`{"format":"x"} {}`, ReasonBadJSON},
		"duplicate":      {`{"until":1,"until":2}`, ReasonBadJSON},
		"not-utf8":       {"{\"format\":\"\xff\"}", ReasonBadJSON},
		"big-integer":    {`{"until":9007199254740993}`, ReasonBadJSON},
		"wrong-shape":    {`{"until":"soon"}`, ReasonBadJSON},
		"empty":          {``, ReasonBadJSON},
		"deep":           {strings.Repeat("[", 33) + strings.Repeat("]", 33), ReasonBadJSON},
		"bom":            {"\xef\xbb\xbf{}", ReasonBadJSON},
		"nul-in-content": {"{\"format\":\"a\"}\x00", ReasonBadJSON},
		"null-until":     {`{"until":null}`, ReasonBadJSON},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(f.path, name+".json")
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			v := cooldown{Format: "kept"}
			wantReason(t, f.dir.ReadJSON(name+".json", r, &v), c.want)
			if v.Format != "kept" {
				t.Fatalf("a refused read changed the value: %+v", v)
			}
		})
	}
	t.Run("folder-and-missing", func(t *testing.T) {
		mkdirMode(t, filepath.Join(f.path, "sub"), 0o750)
		_, err := f.dir.Read("sub", r)
		wantReason(t, err, ReasonNotRegular)
		_, err = f.dir.Read("never.json", r)
		wantReason(t, err, ReasonMissing)
	})
	t.Run("case-variant", func(t *testing.T) { caseVariantIgnored(t, f, r) })
	t.Run("no-content-in-errors", func(t *testing.T) { noContentInErrors(t, f, r) })
	t.Run("valid", func(t *testing.T) { validWithUnknownMember(t, f, r) })
}

func validWithUnknownMember(t *testing.T, f fixture, r FileRule) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.path, "ok.json"), []byte(`{"format":"nmb-x/1","until":5.5,"new":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var v cooldown
	if err := f.dir.ReadJSON("ok.json", r, &v); err != nil || v.Until != 5.5 {
		t.Fatalf("a valid file with an unknown member: %+v, %v", v, err)
	}
}

// caseVariantIgnored (review round 1): a member whose name differs from a field's only by case
// is an unknown member and is ignored; it never gives or replaces the field's value
// (encoding/json alone reads until 99 from both files).
func caseVariantIgnored(t *testing.T, f fixture, r FileRule) {
	t.Helper()
	for content, want := range map[string]float64{`{"until":1,"UNTIL":99}`: 1, `{"UNTIL":99,"until":1}`: 1, `{"Until":99}`: 0} {
		if err := os.WriteFile(filepath.Join(f.path, "case.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		var v cooldown
		if err := f.dir.ReadJSON("case.json", r, &v); err != nil || v.Until != want {
			t.Errorf("%s: until %v, %v; want %v", content, v.Until, err, want)
		}
	}
}

// noContentInErrors (review round 1): the error of a file that does not parse says where, never
// with which bytes (encoding/json's text "invalid character 'h'" would put file content into a
// log line).
func noContentInErrors(t *testing.T, f fixture, r FileRule) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.path, "word.json"), []byte(`{"until":hunter2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var v cooldown
	err := f.dir.ReadJSON("word.json", r, &v)
	wantReason(t, err, ReasonBadJSON)
	if strings.Contains(err.Error(), "'h'") || strings.Contains(err.Error(), "hunter") {
		t.Fatalf("the error quotes the file's content: %v", err)
	}
}

// T-C03-79 (O-F04-345): "absent" lines per change of state and of reason, never per read: 1,000
// reads of a missing absent_normal file give one info line; a missing file without the mark
// gives one warn line; a file that disappears and comes back gives two lines; a change of the
// reason gives a line.
func TestAbsentLinesPerChange(t *testing.T) {
	f := newFixture(t)
	var got []Notice
	rd := NewReader(func(n Notice) { got = append(got, n) })
	normal := fileRule()
	normal.AbsentNormal = true
	var v cooldown
	for i := 0; i < 1000; i++ {
		_ = rd.ReadJSON(f.dir, "pause.json", normal, &v)
	}
	want(t, got, []Notice{{EventAbsent, LevelInfo, "STATE/speed/pause.json", ReasonMissing}})
	got = nil
	for i := 0; i < 1000; i++ {
		_ = rd.ReadJSON(f.dir, "other.json", fileRule(), &v)
	}
	want(t, got, []Notice{{EventAbsent, LevelWarn, "STATE/speed/other.json", ReasonMissing}})
	got = nil
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(f.path, "flap.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"until":1}`)
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v) // present at the first read: no line
	_ = os.Remove(filepath.Join(f.path, "flap.json"))
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v)
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v)
	write(`{"until":2}`)
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v)
	write(`{"until":`)
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v)
	_ = rd.ReadJSON(f.dir, "flap.json", fileRule(), &v)
	want(t, got, []Notice{
		{EventAbsent, LevelWarn, "STATE/speed/flap.json", ReasonMissing},
		{EventPresent, LevelInfo, "STATE/speed/flap.json", ""},
		{EventAbsent, LevelWarn, "STATE/speed/flap.json", ReasonBadJSON},
	})
}

func want(t *testing.T, got, want []Notice) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("notices %+v, want %+v", got, want)
	}
}

// growing is a kernel whose fstat shows a file as empty: the file grows after the check.
type growing struct{ *failOps }

func (g growing) Fstat(fd int, st *syscall.Stat_t) error {
	if err := g.failOps.Fstat(fd, st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
		st.Size = 0
	}
	return nil
}

// T-FILE-2's size limit, each of its two checks alone (review round 2, security minor 4): a
// file that grows after the fstat check is still refused by the read, which stops at max_bytes
// + 1; an oversized file is refused by the fstat check before anything is read.
func TestStrictReadBoundsEach(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.path, "big.json"), []byte(strings.Repeat(" ", 64)+"{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := fileRule()
	r.MaxBytes = 16
	_, err := withOps(f.dir, growing{&failOps{}}).Read("big.json", r)
	wantReason(t, err, ReasonOversized)
	counting := &failOps{}
	_, err = withOps(f.dir, counting).Read("big.json", r)
	wantReason(t, err, ReasonOversized)
	if n := counting.count("read"); n != 0 {
		t.Fatalf("an oversized file was read (%d read calls) before it was refused", n)
	}
}

// max_bytes has an upper bound (review round 2, gate minor 1): MaxInt64 is refused as a rule, not
// a panic of the read's buffer size; 16 GiB is the largest a rule or a register row may give.
func TestRuleLimits(t *testing.T) {
	f := newFixture(t)
	if err := f.dir.WriteAtomic("small.json", []byte("{}"), fileRule()); err != nil {
		t.Fatal(err)
	}
	r := fileRule()
	for _, bad := range []int64{math.MaxInt64, 16<<30 + 1, 0, -1} {
		r.MaxBytes = bad
		_, err := f.dir.Read("small.json", r)
		wantReason(t, err, ReasonBadRule)
		wantReason(t, f.dir.WriteAtomic("small.json", []byte("{}"), r), ReasonBadRule)
		row := Row{ID: "x", Root: "STATE", Folder: []string{"speed"}, Name: "x.json", OwnerKind: OwnerComponent,
			OwnerComponent: "speed", Group: "nmb-speed", Mode: 0o600, MaxBytes: bad}
		if row.Check() == nil {
			t.Fatalf("a register row with max_bytes %d was accepted", bad)
		}
	}
	r.MaxBytes = 16 << 30
	if got, err := f.dir.Read("small.json", r); err != nil || string(got) != "{}" {
		t.Fatalf("max_bytes 16 GiB: %q, %v", got, err)
	}
}
