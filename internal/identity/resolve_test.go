package identity

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeFiles is a Files with fixed reads and a recorded write.
type fakeFiles struct {
	native, python Read
	writeErr       error
	written        []string
}

func (f *fakeFiles) ReadNative() Read { return f.native }
func (f *fakeFiles) ReadPython() Read { return f.python }
func (f *fakeFiles) WriteNative(id string) error {
	f.written = append(f.written, id)
	return f.writeErr
}

func present(s string) Read { return Read{State: Present, Data: []byte(s)} }

var (
	absent  = Read{State: Absent}
	broken  = Read{State: Unreadable, Reason: "permission"}
	writes  = Facts{Writes: true, CollectorNative: true}
	readsPy = Facts{Writes: false, CollectorNative: false}
)

// randomBytes is a fixed random source: every byte maps to an alphabet character.
func randomBytes() *bytes.Reader {
	return bytes.NewReader(bytes.Repeat([]byte{0, 1, 2, 3, 30, 247}, 16))
}

// TestGenerate (F04c-R15): nmb-xxxx-xxxx-xxxx from the alphabet; bytes from 248 up are skipped.
func TestGenerate(t *testing.T) {
	id, err := Generate(bytes.NewReader(append(bytes.Repeat([]byte{248, 255}, 8), bytes.Repeat([]byte{0, 30}, 20)...)))
	if err != nil || id != "nmb-a9a9-a9a9-a9a9" || CheckNative(id) != "" {
		t.Errorf("Generate = %q, %v", id, err)
	}
	if _, err := Generate(bytes.NewReader([]byte{1, 2})); err == nil {
		t.Errorf("a short random source must fail, never give a short id")
	}
}

// TestCheckNative (O-F04-040, O-F04-350, O-F04-357, B22).
func TestCheckNative(t *testing.T) {
	cases := map[string]string{
		"nmb-0000-test-1": "", "nmb-k7q2-x9mf-3hwd": "", "nmb-abcdef": "", "nmb-" + strings.Repeat("a", 36): "",
		"nmb-abcde": ReasonLength, "nmb-" + strings.Repeat("a", 37): ReasonLength,
		"nmb-abc_defgh": ReasonCharset, "nmb-abc defgh": ReasonCharset, "nmb-abécdefghijklmno": ReasonCharset,
		"box-abcdefgh": ReasonFormat, "": ReasonFormat, "NMB-abcdefgh": ReasonFormat,
	}
	// 40 characters in 41 bytes: the charset is checked before the length (O-F04-040, B22)
	cases["nmb-"+strings.Repeat("a", 35)+"é"] = ReasonCharset
	for in, want := range cases {
		if got := CheckNative(in); got != want {
			t.Errorf("CheckNative(%q) = %q, want %q", in, got, want)
		}
	}
	if id := "nmb-abécdefghijklmno"; !PythonAccepts(id) || len(id) <= 20 {
		t.Errorf("the 20-character id with one non-ASCII letter is one Python accepted")
	}
}

// TestBoxUIDOrder is TestBoxUID* of brief 6.3 on the order of 3.5 (REQ-RE-0169, KF-0296,
// C01-R02, C01-R09, T-13).
func TestBoxUIDOrder(t *testing.T) {
	cases := []struct {
		name   string
		files  fakeFiles
		facts  Facts
		want   Result
		writes int
	}{
		{"native kept", fakeFiles{native: present("nmb-k7q2-x9mf-3hwd\n"), python: present("nmb-other-id-1")}, writes,
			Result{ID: "nmb-k7q2-x9mf-3hwd", Status: StatusOK}, 0},
		{"native unreadable: never replaced", fakeFiles{native: broken, python: present("nmb-0000-test-1")}, writes,
			Result{Status: StatusUnreadable, Events: []Event{{Kind: EventUnreadable}}}, 0},
		{"generated", fakeFiles{native: absent, python: absent}, writes,
			Result{ID: "nmb-abcd-99ab-cd99", Status: StatusCreated, Events: []Event{{Kind: EventCreated}}}, 1},
		{"python taken over", fakeFiles{native: absent, python: present(" nmb-0000-test-1 \n")}, writes,
			Result{ID: "nmb-0000-test-1", Status: StatusMigrated}, 1},
		{"python used while reading only", fakeFiles{native: absent, python: present("nmb-0000-test-1")}, readsPy,
			Result{ID: "nmb-0000-test-1", Status: StatusPythonFile}, 0},
		{"python unreadable", fakeFiles{native: absent, python: broken}, writes,
			Result{Status: StatusUnreadable, Events: []Event{{Kind: EventUnreadable}}}, 0},
		{"python charset replaced", fakeFiles{native: absent, python: present("nmb-abécdefghijklmno")}, writes,
			Result{ID: "nmb-abcd-99ab-cd99", Status: StatusReplaced, Events: []Event{{Kind: EventReplaced, Reason: ReasonCharset}}}, 1},
		{"native outside the rule, python good", fakeFiles{native: present("nmb-a_b"), python: present("nmb-0000-test-1")}, writes,
			Result{ID: "nmb-0000-test-1", Status: StatusMigrated, Events: []Event{{Kind: EventReplaced, Reason: ReasonCharset}}}, 1},
		// brief 3.5 step 3: an accepted Python id is written in the mode writes whatever the
		// collector is; the collector condition is step 4's (generation)
		{"python taken over, collector on python", fakeFiles{native: absent, python: present("nmb-0000-test-1")},
			Facts{Writes: true}, Result{ID: "nmb-0000-test-1", Status: StatusMigrated}, 1},
		{"collector on python: no id", fakeFiles{native: absent, python: absent}, Facts{Writes: true}, Result{Status: StatusPythonSide}, 0},
		{"reading only: waiting", fakeFiles{native: absent, python: absent}, Facts{CollectorNative: true}, Result{Status: StatusWaiting}, 0},
		{"write fails: no id", fakeFiles{native: absent, python: absent, writeErr: errors.New("disk")}, writes,
			Result{Status: StatusWriteFailed}, 1},
	}
	for _, tc := range cases {
		f := tc.files
		got := Resolve(&f, tc.facts, randomBytes())
		if !reflect.DeepEqual(got, tc.want) || len(f.written) != tc.writes {
			t.Errorf("%s: %+v (writes %v), want %+v (%d writes)", tc.name, got, f.written, tc.want, tc.writes)
		}
	}
}

// FuzzBoxUIDFile fuzzes the reader of either box id file (brief 6.2; the Python file is
// outside input): never panics; an accepted id is ASCII, starts with nmb- and has 10-40
// characters, and Python's rule accepts it too.
func FuzzBoxUIDFile(f *testing.F) {
	for _, s := range []string{"nmb-k7q2-x9mf-3hwd\n", "nmb-0000-test-1", "nmb-abécdefghijklmno", "\xff\xfe", " nmb-a "} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		id := IDText(data)
		if CheckNative(id) != "" {
			return
		}
		if !PythonAccepts(id) || len(id) < minLen || len(id) > maxLen || strings.TrimFunc(id, isIDChar) != "" {
			t.Fatalf("accepted %q", id)
		}
	})
}
