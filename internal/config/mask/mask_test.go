package mask

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

type textVector struct {
	ID    string `json:"id"`
	Input struct {
		Text    string `json:"text"`
		Current string `json:"current"`
	} `json:"input"`
	Expect struct {
		Output struct {
			Text   string `json:"text"`
			Edited *bool  `json:"edited"`
		} `json:"output"`
	} `json:"expect"`
}

func readVectors(t testing.TB, group, op string) []textVector {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "spec", "vectors", "config", group, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no vectors in %s: %v", group, err)
	}
	var out []textVector
	for _, p := range files {
		b, err := os.ReadFile(p) // #nosec G304 -- a vector file found below spec/vectors/config
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Op      string       `json:"op"`
			Vectors []textVector `json:"vectors"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if f.Op == op {
			out = append(out, f.Vectors...)
		}
	}
	return out
}

// TestPythonMaskVectors: PythonMask gives Python's own output of mask_secrets at ad3758c for
// every pymask vector (O-F04-171; vectors pymask/*).
func TestPythonMaskVectors(t *testing.T) {
	vs := readVectors(t, "pymask", "pymask")
	if len(vs) < 10 {
		t.Fatalf("only %d pymask vectors", len(vs))
	}
	for _, v := range vs {
		if got := PythonMask(v.Input.Text); got != v.Expect.Output.Text {
			t.Errorf("%s:\n got %q\nwant %q", v.ID, got, v.Expect.Output.Text)
		}
	}
}

// TestMaskVectors: the bootcopy vectors of op "mask" (REQ-RM-1124, KF-0005, REQ-CL-0404).
func TestMaskVectors(t *testing.T) {
	vs := readVectors(t, "bootcopy", "mask")
	if len(vs) == 0 {
		t.Fatal("no mask vectors")
	}
	for _, v := range vs {
		if got := string(Mask([]byte(v.Input.Text))); got != v.Expect.Output.Text {
			t.Errorf("%s:\n got %q\nwant %q", v.ID, got, v.Expect.Output.Text)
		}
	}
}

// TestEditedVectors: the bootcopy vectors of op "edited" (F-04a 3.8.2; bootcopy/unedited,
// bootcopy/no-record-python-rule, bootcopy/bridge-python-written; REQ-CL-0323).
func TestEditedVectors(t *testing.T) {
	vs := readVectors(t, "bootcopy", "edited")
	if len(vs) == 0 {
		t.Fatal("no edited vectors")
	}
	for _, v := range vs {
		if v.Expect.Output.Edited == nil {
			t.Fatalf("%s: no expected edited", v.ID)
		}
		got := EditedWithoutRecord([]byte(v.Input.Text), []byte(v.Input.Current))
		if got != *v.Expect.Output.Edited {
			t.Errorf("%s: edited %v, want %v", v.ID, got, *v.Expect.Output.Edited)
		}
	}
}

// TestMaskEverySecret: every key of class personal or secret of keys.json, given a value, is
// written as the mark; every plain key keeps its value (bootcopy/masks-every-secret generated;
// KF-0085, REQ-RM-1213, REQ-RE-0306, KF-0275).
func TestMaskEverySecret(t *testing.T) {
	var b strings.Builder
	want := map[string]string{}
	masked := 0
	for _, k := range schema.Load().Keys() {
		val := "v4lue-" + strings.ReplaceAll(k.Name, ".", "-")
		b.WriteString("[" + k.Section + "]\n" + k.Key + " = " + val + "\n")
		if k.Class == schema.ClassPlain {
			want[k.Name] = val
			continue
		}
		want[k.Name] = Mark
		masked++
	}
	if masked < 50 {
		t.Fatalf("only %d keys of class personal or secret", masked)
	}
	out := Mask([]byte(b.String()))
	doc := ini.Parse(out)
	for name, w := range want {
		sec, key, _ := strings.Cut(name, ".")
		o, ok := doc.Get(sec, key)
		if !ok || o.Value != w {
			t.Errorf("%s = %q, want %q", name, o.Value, w)
		}
	}
	for _, k := range schema.Load().Keys() {
		if k.Class != schema.ClassPlain && strings.Contains(string(out), "v4lue-"+strings.ReplaceAll(k.Name, ".", "-")) {
			t.Errorf("value of %s in the output", k.Name)
		}
	}
}

// TestMaskLegacyAdminPassword: the plain legacy admin_password and the hash never reach the copy
// (REQ-CL-0404; F-04a 3.7 point 6).
func TestMaskLegacyAdminPassword(t *testing.T) {
	in := "[web]\nadmin_password = Chosen-Pass-Example\nadmin_password_hash = $pbkdf2-sha256$i=600000$c2FsdA$a2V5\n"
	out := string(Mask([]byte(in)))
	if strings.Contains(out, "Chosen-Pass") || strings.Contains(out, "pbkdf2") {
		t.Fatalf("admin password in the copy: %q", out)
	}
}

// TestBootCopyText: the header lines come first as comments; the rest is Mask (F-04a 3.7 point 3).
func TestBootCopyText(t *testing.T) {
	in := []byte("[network]\nwifi_psk = x7x7x7x7x7x7\n")
	got := string(BootCopyText(in, []string{"Line one", "two\nlines"}))
	want := "# Line one\n# two\n# lines\n[network]\nwifi_psk = " + Mark + "\n"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if DriveBody(got) != DriveBody(string(Mask(in))) {
		t.Fatal("header lines count as settings")
	}
}

// TestEditedByRecord: the copy counts as edited exactly when its SHA-256 differs from the
// record (F-04a 3.7 point 4, 3.8.2; bootcopy/unedited, bootcopy/edited-while-running).
func TestEditedByRecord(t *testing.T) {
	copyText := []byte("[a]\nx = 1\n")
	rec := sha256.Sum256(copyText)
	if EditedByRecord(copyText, rec) {
		t.Fatal("unedited copy reported edited")
	}
	if !EditedByRecord([]byte("[a]\nx = 2\n"), rec) {
		t.Fatal("edited copy not reported")
	}
}

// TestEditedWithoutRecord: without a record, a copy written by either mask of the current file
// is not an edit, a person's change is (F-04a 3.8.2; F-04b 3.15 point 9).
func TestEditedWithoutRecord(t *testing.T) {
	cur := []byte("# c\n[network]\nwifi_psk: x7x7x7x7x7x7\nwifi_channel = 6\n")
	if EditedWithoutRecord(BootCopyText(cur, []string{"h"}), cur) {
		t.Fatal("native copy taken as an edit")
	}
	if EditedWithoutRecord([]byte(PythonMask(string(cur))), cur) {
		t.Fatal("Python's copy taken as an edit")
	}
	if !EditedWithoutRecord([]byte("[network]\nwifi_channel = 11\n"), cur) {
		t.Fatal("a person's edit not seen")
	}
}

// TestMaskUsesClassColumn: Mask's decision is the class column of keys.json and nothing else:
// for every key, plain is kept and personal or secret is masked (REQ-CL-0391, O-F04-155: [web]
// host is class I and masked).
func TestMaskUsesClassColumn(t *testing.T) {
	for _, k := range schema.Load().Keys() {
		if got := Plain(k.Section, k.Key); got != (k.Class == schema.ClassPlain) {
			t.Errorf("%s: plain %v, class %s", k.Name, got, k.Class)
		}
	}
	if out := string(Mask([]byte("[web]\nhost = 192.0.2.10\n"))); !strings.Contains(out, "host = "+Mark) {
		t.Fatalf("[web] host not masked: %q", out)
	}
}

// pyLineRef is a second, regular-expression form of _CONFIG_LINE for the fuzz cross-check.
var pyLineRef = regexp.MustCompile("^([\t\n\v\f\r\x1c-\x1f \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]*)" +
	"([A-Za-z0-9_.-]+)([\t\n\v\f\r\x1c-\x1f \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]*=" +
	"[\t\n\v\f\r\x1c-\x1f \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]*)(.*)$")

func pythonMaskRef(text string) string {
	var out []string
	masking := false
	for _, line := range pySplitLines(text) {
		if masking && len(line) > 0 && (line[0] == ' ' || line[0] == '\t') && pyStrip(line) != "" {
			continue
		}
		masking = false
		m := pyLineRef.FindStringSubmatch(line)
		if m != nil && pyStrip(m[4]) != "" && (pySecretKey.MatchString(m[2]) || pyPersonalKey.MatchString(m[2])) {
			line, masking = m[1]+m[2]+m[3]+Mark, true
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}

func addSeeds(f *testing.F) {
	for _, v := range readVectors(f, "pymask", "pymask") {
		f.Add(v.Input.Text)
	}
	f.Add("[web]\nadmin_password = a\n  b\n[x]\nk = v\n  w\n[]\nz = 1\n")
}

// FuzzPythonMask: PythonMask agrees with the regular-expression form of Python's rule on any
// text (O-F04-171; the pymask goldens pin the line splitting).
func FuzzPythonMask(f *testing.F) {
	addSeeds(f)
	f.Fuzz(func(t *testing.T, text string) {
		if !strings.Contains(text, "\x00") && strings.ToValidUTF8(text, "") == text {
			if got, want := PythonMask(text), pythonMaskRef(text); got != want {
				t.Fatalf("PythonMask(%q) = %q, reference %q", text, got, want)
			}
		}
	})
}

// maskModel is what Mask must write for each key line of text, in order.
func maskModel(text string) []ini.Entry {
	var opts []ini.Entry
	entries := ini.Parse([]byte(text)).Entries()
	for i, e := range entries {
		if e.Kind != ini.KindOption {
			continue
		}
		if continued(entries, i) || (e.Value != "" && !Plain(e.Section, e.Key)) {
			e.Value = Mark
		}
		opts = append(opts, e)
	}
	return opts
}

// FuzzMask: no value of a personal, secret or unknown key, the legacy plain admin_password
// included, and no continuation line reaches the output; plain one-line values are kept
// (REQ-RM-1078, REQ-RM-1124, KF-0085).
func FuzzMask(f *testing.F) {
	addSeeds(f)
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > ini.MaxLineBytes/2 {
			return // a rewritten line may pass the reader's line limit; it is dropped, never leaked
		}
		opts := maskModel(text)
		var got []ini.Entry
		for _, e := range ini.Parse(Mask([]byte(text))).Entries() {
			if e.Kind == ini.KindContinuation {
				t.Fatalf("continuation line in the output of %q", text)
			}
			if e.Kind == ini.KindOption {
				got = append(got, e)
			}
		}
		if len(got) != len(opts) {
			t.Fatalf("%d key lines, want %d (input %q)", len(got), len(opts), text)
		}
		for i := range got {
			if got[i].Key != opts[i].Key || got[i].Value != opts[i].Value || got[i].Section != opts[i].Section {
				t.Fatalf("option %d: got %+v want %+v (input %q)", i, got[i], opts[i], text)
			}
		}
	})
}
