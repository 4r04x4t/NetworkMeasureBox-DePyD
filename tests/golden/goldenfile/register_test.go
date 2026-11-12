package goldenfile

import (
	"strings"
	"testing"
)

// Hashes of testdata/register-planted.md computed by an independent implementation of section 4
// rule 4 (Python, NFC, the brief's serialisation), so the Go code is checked against the rule,
// not against itself.
const (
	plantedHash901 = "262dbf5dfe95535b570cde3c5070263e44d4f31581b2f6f004bfc0cf9f507738"
	plantedHash902 = "f302cb493970cc32b83d07604392f090ce09cb53c3ea0b8d9f4f85022a8c281b"
)

func plantedRegister(t *testing.T) string {
	t.Helper()
	data, err := readTestFile("testdata/register-planted.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReviewHashOfTheRule(t *testing.T) {
	reg, err := ParseRegister(plantedRegister(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Entries["KF-0901"].Hash; got != plantedHash901 {
		t.Errorf("KF-0901 hash %s, want %s", got, plantedHash901)
	}
	if got := reg.Entries["KF-0902"].Hash; got != plantedHash902 {
		t.Errorf("KF-0902 hash %s, want %s", got, plantedHash902)
	}
	if p := reg.Entries["KF-0901"].Packages; strings.Join(p, ",") != "X-91,Y-92,Z-93a" {
		t.Errorf("packages %v", p)
	}
	if got := reg.EntriesNaming("Y-92"); strings.Join(got, ",") != "KF-0901,KF-0902" {
		t.Errorf("entries naming Y-92: %v", got)
	}
}

// T-REV-4, the hash part: a change of a defining field changes exactly that entry's hash; the
// fields that are not hashed, another entry, white space and CRLF change nothing.
func TestReviewHashChangesOnlyWithDefiningFields(t *testing.T) {
	text := plantedRegister(t)
	changing := map[string][2]string{
		"heading":           {"A planted fault of the harness", "A planted fault of the harnesses"},
		"area":              {"- Area: Harness\n- What went wrong: The planted", "- Area: Harnesses\n- What went wrong: The planted"},
		"what went wrong":   {"did a thing", "did one thing"},
		"correct behaviour": {"does the thing once", "does it once"},
		"package":           {"X-91 (also", "X-94 (also"},
	}
	for name, e := range changing {
		if got := changedEntries(t, text, strings.Replace(text, e[0], e[1], 1)); got != "KF-0901" {
			t.Errorf("%s edit changed %q, want KF-0901", name, got)
		}
	}
	unchanged := map[string]string{
		"status go":     strings.Replace(text, "- Status, Go: open", "- Status, Go: fixed (test passes)", 1),
		"status c":      strings.Replace(text, "- Status, C: not started", "- Status, C: open", 1),
		"status python": strings.Replace(text, "- Status, Python: open", "- Status, Python: fixed", 1),
		"native go":     strings.Replace(text, "- Native test, Go: none yet", "- Native test, Go: TestX", 1),
		"native c":      strings.Replace(text, "- Native test, C: none yet (step 2)", "- Native test, C: test_x", 1),
		"spec vector":   strings.Replace(text, "- Spec vector: none yet (F-07)", "- Spec vector: spec/vectors/x.json", 1),
		"source":        strings.Replace(text, "- Source: tests/golden", "- Source: docs/other", 1),
		"fix commit":    strings.Replace(text, "- Python fix commit: none", "- Python fix commit: abc1234", 1),
		"whitespace":    strings.Replace(text, "The planted code does", "The planted  code\tdoes ", 1),
		"crlf copy":     strings.ReplaceAll(text, "\n", "\r\n"),
	}
	for name, edited := range unchanged {
		if edited == text {
			t.Fatalf("%s: edit did not apply", name)
		}
		if got := changedEntries(t, text, edited); got != "" {
			t.Errorf("%s edit changed %q, want nothing", name, got)
		}
	}
}

func changedEntries(t *testing.T, before, after string) string {
	t.Helper()
	a, err := ParseRegister(before)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseRegister(after)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, id := range a.Order {
		if a.Entries[id].Hash != b.Entries[id].Hash {
			out = append(out, id)
		}
	}
	return strings.Join(out, ",")
}

func TestRegisterRefusesTextThatNeedsNormalisation(t *testing.T) {
	text := strings.Replace(plantedRegister(t), "The value is exact.", "The value is exacté.", 1)
	if _, err := ParseRegister(text); err == nil {
		t.Error("a combining accent was hashed without normalisation")
	}
}

func TestMissingFieldIsIncomplete(t *testing.T) {
	text := strings.Replace(plantedRegister(t), "- Area: Harness\n- What went wrong: The second", "- What went wrong: The second", 1)
	reg, err := ParseRegister(text)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Entries["KF-0902"].Complete {
		t.Error("an entry without Area counts as complete")
	}
}

// The real register parses and every entry has its hashed fields (checked over all entries).
func TestRealRegisterParses(t *testing.T) {
	data, err := readTestFile("../../../" + RegisterFile)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := ParseRegister(string(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range reg.Order {
		if !reg.Entries[id].Complete || len(reg.Entries[id].Packages) == 0 {
			t.Errorf("%s: incomplete or without a package", id)
		}
	}
	if len(reg.Order) < 294 {
		t.Errorf("%d entries, the register has at least 294", len(reg.Order))
	}
}

// The package ids of an entry are whole ids (not the ends of KF-0012 or REQ-RM-1234), and an entry
// ends at the next heading of any level, so a field line in a later section is not its field
// (verifier F-05a round 2, minor 3).
func TestRegisterEntryBounds(t *testing.T) {
	const text = "### KF-0905: Planted\n\n- Area: Harness\n- What went wrong: x\n- Correct behaviour: y\n" +
		"- Package that proves it: C-01 (see KF-0012 and REQ-RM-1234; also F-05a)\n\n" +
		"## A later section\n\n- Area: not a field of KF-0905\n"
	reg, err := ParseRegister(text)
	if err != nil {
		t.Fatal(err)
	}
	e := reg.Entries["KF-0905"]
	if strings.Join(e.Packages, ",") != "C-01,F-05a" {
		t.Errorf("packages %v, want C-01 and F-05a", e.Packages)
	}
	if !e.Complete {
		t.Error("an Area line of a later section made the entry incomplete")
	}
	if got := reg.EntriesNaming("M-12"); len(got) != 0 {
		t.Errorf("REQ-RM-1234 named M-12: %v", got)
	}
}
