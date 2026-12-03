package export

import (
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// T-FORMULA. REQ-CL-0018, REQ-RE-0009, KF-0129: one vector per formula trigger (=, +, -, @, TAB,
// CR, LF, a trigger after spaces, each full-width form), the mark "--" unchanged, RFC 4180
// quoting (spec/vectors/export/cell.json).
func TestREQCL0018_KF0129_CellVectors(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range loadVectors(t, "cell", "cell", 30) {
		var in struct{ Text, Hex string }
		var want struct {
			Cell    string
			CellHex string `json:"cell_hex"`
		}
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		text, wantCell := in.Text, want.Cell
		if in.Hex != "" {
			text = string(unhex(t, in.Hex))
		}
		if want.CellHex != "" {
			wantCell = string(unhex(t, want.CellHex))
		}
		if got := string(appendCell(nil, text)); got != wantCell {
			t.Errorf("%s: cell of %q = %q, want %q", v.ID, text, got, wantCell)
		}
		seen[strings.TrimPrefix(v.ID, "export.cell.")] = true
	}
	for _, name := range []string{"trigger-eq", "trigger-plus", "trigger-minus", "trigger-at", "trigger-tab", "trigger-cr",
		"trigger-lf", "trigger-after-spaces", "trigger-fullwidth-eq", "trigger-fullwidth-plus", "trigger-fullwidth-minus",
		"trigger-fullwidth-at", "missing-mark"} {
		if !seen[name] {
			t.Errorf("no vector for %s", name)
		}
	}
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// T-FORMULA: a number cell is written as it is; a negative number is a number, not a formula.
func TestREQCL0018_NumberCellsAreNotGuarded(t *testing.T) {
	var out bytes.Buffer
	w := NewWriter(&out, Plain())
	w.Number(Float(ptr(-1.5)))
	w.Number(Int(-7))
	w.Text("-1.5") // the same characters as text from outside are guarded
	w.Number(Num{})
	w.EndRow()
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "-1.5,-7,\"'-1.5\",\r\n"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// T-RFC. REQ-RE-0009: rows end with CRLF, the plain dialect uses commas and no byte order mark;
// the spreadsheet dialect uses semicolons and starts with the UTF-8 byte order mark, once.
func TestREQRE0009_Dialects(t *testing.T) {
	row := func(d Dialect) string {
		var out bytes.Buffer
		w := NewWriter(&out, d)
		for range 2 {
			w.Text("a;b")
			w.Text("c,d")
			w.Text("--")
			w.EndRow()
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got, want := row(Plain()), "\"a;b\",\"c,d\",--\r\n\"a;b\",\"c,d\",--\r\n"; got != want {
		t.Errorf("plain = %q, want %q", got, want)
	}
	if got, want := row(Spreadsheet()), "\xef\xbb\xbf\"a;b\";\"c,d\";--\r\n\"a;b\";\"c,d\";--\r\n"; got != want {
		t.Errorf("spreadsheet = %q, want %q", got, want)
	}
	if got := row(Dialect{Delimiter: '\n'}); got != row(Plain()) {
		t.Errorf("a delimiter that is not ; must be a comma, got %q", got)
	}
}

// T-RFC. REQ-RE-0009: what a standard CSV reader gets back is the cleaned text, with the single
// quote of a guarded cell (the known limit of RT-EXP-1 5.2).
func TestREQRE0009_ReadsBackWithAStandardReader(t *testing.T) {
	cells := []string{"plain", "a,b", "say \"hi\"", " lead", "trail ", "=1+1", "a\r\nb", "", "--", "x;y"}
	want := []string{"plain", "a,b", "say \"hi\"", " lead", "trail ", "'=1+1", "a  b", "", "--", "x;y"}
	var out bytes.Buffer
	w := NewWriter(&out, Plain())
	for _, c := range cells {
		w.Text(c)
	}
	w.EndRow()
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	rec, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(rec) != 1 {
		t.Fatalf("read back: %v, %d records", err, len(rec))
	}
	for i := range want {
		if rec[0][i] != want[i] {
			t.Errorf("cell %d = %q, want %q", i, rec[0][i], want[i])
		}
	}
}

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

// The first write error is kept and returned by Flush.
func TestWriterKeepsTheWriteError(t *testing.T) {
	boom := errors.New("client gone")
	w := NewWriter(failWriter{boom}, Plain())
	w.Text("x")
	w.EndRow()
	if err := w.Flush(); !errors.Is(err, boom) {
		t.Errorf("Flush = %v, want the write error", err)
	}
}

func isTrigger(r rune) bool {
	return strings.ContainsRune("=+-@\t\r\n\uff1d\uff0b\uff0d\uff20", r)
}

// checkCell holds the properties of F-CELL for one input and one delimiter.
func checkCell(t *testing.T, text string, d Dialect) {
	t.Helper()
	var out bytes.Buffer
	w := NewWriter(&out, d)
	w.Text("x")
	w.Text(text)
	w.Text("y")
	w.EndRow()
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimPrefix(out.String(), bom)
	if !strings.HasSuffix(line, "\r\n") || strings.ContainsAny(strings.TrimSuffix(line, "\r\n"), "\r\n") || !utf8.ValidString(line) {
		t.Fatalf("%q: not one UTF-8 line: %q", text, line)
	}
	r := csv.NewReader(strings.NewReader(line))
	r.Comma = rune(w.delim)
	rec, err := r.ReadAll()
	if err != nil || len(rec) != 1 || len(rec[0]) != 3 || rec[0][0] != "x" || rec[0][2] != "y" {
		t.Fatalf("%q: line %q reads back as %q, %v", text, line, rec, err)
	}
	cell := rec[0][1]
	first, _ := utf8.DecodeRuneInString(strings.TrimLeft(cell, " "))
	if cell != missingMark && cell != "" && isTrigger(first) {
		t.Fatalf("%q: cell %q starts a formula", text, cell)
	}
	if strings.IndexFunc(cell, isControl) >= 0 {
		t.Fatalf("%q: cell %q holds a control character", text, cell)
	}
}

// F-CELL. REQ-CL-0018, REQ-RE-0009: any bytes become one parsable CSV line whose cell never
// starts a formula and holds no control character, in both dialects.
func FuzzCell(f *testing.F) {
	for _, s := range []string{"", "=1", " \t=1", "\uff1d1", "--", "a,b", "a;b", "\"", "a\r\nb", "\xff\xfe", "\u2028@x",
		"' =x", "\x00+", " ", "-", "\"\"", "a\"b,c;d \x1b[0m"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		checkCell(t, text, Plain())
		checkCell(t, text, Spreadsheet())
	})
}
