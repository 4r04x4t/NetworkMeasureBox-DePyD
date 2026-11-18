package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func readSpec(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "config", name)) // #nosec G304 -- a spec file of this repository, named by the test
	if err != nil {
		t.Fatalf("reading spec/config/%s: %v", name, err)
	}
	return b
}

// TestScheduleWordsMatchSpec: the built-in table equals spec/config/migrate-schedule.json.
func TestScheduleWordsMatchSpec(t *testing.T) {
	var f struct {
		Schema          string   `json:"$schema"`
		Format          int      `json:"format"`
		Desc            string   `json:"desc"`
		Every           string   `json:"every"`
		MaxDigits       int      `json:"max_digits"`
		Minutes         []string `json:"minutes"`
		Seconds         []string `json:"seconds"`
		PythonTrailingS []string `json:"python_trailing_s"`
	}
	dec := json.NewDecoder(strings.NewReader(string(readSpec(t, "migrate-schedule.json"))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatal(err)
	}
	got := ScheduleWords{Every: f.Every, Seconds: f.Seconds, Minutes: f.Minutes, PythonTrailingS: f.PythonTrailingS,
		MaxDigits: f.MaxDigits}
	if !reflect.DeepEqual(got, DefaultScheduleWords()) || f.Format != 1 {
		t.Errorf("migrate-schedule.json %+v differs from DefaultScheduleWords %+v", got, DefaultScheduleWords())
	}
}

type schedCase struct {
	in, want            string
	rounded             bool
	readAs, pythonRan   string
	refused, noPyResult bool
}

// scheduleCases are the forms of brief 3.6 and F-04a 3.11.5 (REQ-RE-0098, REQ-CL-0427,
// O-F04-186, O-F04-187, decision Q1). Python's results were computed from
// normalize_cron_expression and parse_cron_field at ad3758c (read in the brief, 1.3).
func scheduleCases() []schedCase {
	return []schedCase{
		{in: "10s", want: "*/10 * * * * *"}, {in: "30 sec", want: "*/30 * * * * *"},
		{in: "every 20s", want: "*/20 * * * * *"}, {in: "15 MP", want: "*/15 * * * * *"},
		{in: "5 másodperc", want: "*/5 * * * * *"}, {in: "5 MÁSODPERCENKÉNT", want: "*/5 * * * * *"},
		{in: "90s", want: "*/1 * * * *", rounded: true}, {in: "*/90s", want: "*/1 * * * *", rounded: true},
		{in: "120 seconds", want: "*/2 * * * *"}, {in: "7200s", want: "0 */2 * * *"},
		{in: "15 perc", want: "*/15 * * * *"}, {in: "5m", want: "*/5 * * * *"}, {in: "05m", want: "*/5 * * * *"},
		{in: "5M", want: "*/5 * * * *"}, {in: "*/5m", want: "*/5 * * * *"}, {in: "every 15 min", want: "*/15 * * * *"},
		{in: "20 percenként", want: "*/20 * * * *"}, {in: "10 mins", want: "*/10 * * * *"},
		{in: "90m", want: "0 */1 * * *", rounded: true}, {in: "70 min", want: "0 */1 * * *", rounded: true},
		{in: "120 minute", want: "0 */2 * * *"}, {in: "3000m", want: "0 */23 * * *", rounded: true},
		{in: "10", want: "*/10 * * * *"}, {in: "59", want: "*/59 * * * *"}, {in: "60", want: "0 */1 * * *"},
		{in: "*/10", want: "*/10 * * * *"}, {in: "*/90", want: "0 * * * *", rounded: true},
		{in: "10 minutes", want: "*/10 * * * *", readAs: "seconds", pythonRan: "*/10 * * * * *"},
		{in: "every 5 minutes", want: "*/5 * * * *", readAs: "seconds", pythonRan: "*/5 * * * * *"},
		{in: "every 10", refused: true, pythonRan: "0 * * * *"},
		{in: "0m", refused: true, pythonRan: "* * * * *"}, {in: "0", refused: true, pythonRan: "* * * * *"},
		{in: "*/0", refused: true, pythonRan: "* * * * *"}, {in: "0s", refused: true, pythonRan: "*/1 * * * * *"},
		{in: "1a2 min", refused: true, noPyResult: true}, {in: "5 perces", refused: true, noPyResult: true},
		{in: "-5m", refused: true, noPyResult: true}, {in: "+5m", refused: true, noPyResult: true},
		{in: "5 10 min", refused: true, noPyResult: true}, {in: "1234567m", refused: true, noPyResult: true},
		{in: "", refused: true, noPyResult: true}, {in: "every", refused: true, noPyResult: true},
		{in: "5 ms", refused: true, noPyResult: true}, {in: "५m", refused: true, noPyResult: true},
	}
}

func TestConvertSchedule(t *testing.T) {
	w := DefaultScheduleWords()
	for _, tc := range scheduleCases() {
		c := w.ConvertSchedule(tc.in)
		want := Conversion{Old: tc.in, New: tc.want, Converted: !tc.refused, Rounded: tc.rounded,
			PythonReadAs: tc.readAs, PythonRan: tc.pythonRan}
		if c != want {
			t.Errorf("ConvertSchedule(%q) = %+v, want %+v", tc.in, c, want)
		}
		if c.Converted && !validCron(c.New) {
			t.Errorf("ConvertSchedule(%q) wrote %q, which is no cron text of F-04a 3.3", tc.in, c.New)
		}
	}
}

func TestScheduleNotice(t *testing.T) {
	w := DefaultScheduleWords()
	n := ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule("10 minutes"), "0 * * * *")
	want := map[string]string{"old": "10 minutes", "new": "*/10 * * * *", "python_read_as": "seconds",
		"python_ran": "*/10 * * * * *"}
	if n.Code != CodeScheduleConverted || n.Key != "speedtest.schedule_cron" || !reflect.DeepEqual(n.Params, want) {
		t.Errorf("notice %+v", n)
	}
	n = ScheduleNotice("iperf.schedule_cron", w.ConvertSchedule("every 10"), "0 */12 * * *")
	want = map[string]string{"old": "every 10", "default": "0 */12 * * *", "python_ran": "0 * * * *"}
	if n.Code != CodeShorthandRefused || !reflect.DeepEqual(n.Params, want) {
		t.Errorf("refused notice %+v", n)
	}
	n = ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule("90 min"), "0 * * * *")
	if n.Params["rounded"] != "true" || n.Params["new"] != "0 */1 * * *" {
		t.Errorf("rounded notice %+v", n)
	}
}

// TestScheduleNoticeShownText (O-F04-136): the Python text in params.old is outside input; it
// is shown escaped (C0, C1, DEL, U+2028/2029 and the bidi controls as \u{...}) and at most 64
// bytes of it, so a 64 KiB line or a control sequence never reaches the status as is.
func TestScheduleNoticeShownText(t *testing.T) {
	w := DefaultScheduleWords()
	for in, want := range map[string]string{
		"every \x1b[31m10":      `every \u{1b}[31m10`,
		"10 minutes\u202e":      `10 minutes\u{202e}`,
		"a\u2028b\u0085c\x7f":   `a\u{2028}b\u{85}c\u{7f}`,
		"x\xffy":                "x\ufffdy",
		strings.Repeat("é", 40): strings.Repeat("é", 32),
	} {
		n := ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule(in), "0 * * * *")
		if got := n.Params["old"]; got != want || len(got) > maxShownBytes {
			t.Errorf("old of %q: %q, want %q", in, got, want)
		}
	}
	long := ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule(strings.Repeat("\x01", 1000)), "0 * * * *")
	if got := long.Params["old"]; len(got) > maxShownBytes || !strings.HasPrefix(got, `\u{1}\u{1}`) || strings.HasSuffix(got, `\u{`) {
		t.Errorf("a long text: %q (%d bytes)", got, len(got))
	}
}

// validCron checks the three shapes the conversion writes against the cron rules of F-04a 3.3:
// "*/S * * * * *" (seconds, S 1..59), "*/S * * * *" (minutes, S 1..59), "0 */H * * *" (H 1..23),
// and "0 * * * *".
func validCron(s string) bool {
	f := strings.Split(s, " ")
	step := func(field string, hi int) bool {
		n, err := strconv.Atoi(strings.TrimPrefix(field, "*/"))
		return strings.HasPrefix(field, "*/") && err == nil && n >= 1 && n <= hi && strconv.Itoa(n) == field[2:]
	}
	rest := func(from int) bool { return strings.Join(f[from:], " ") == strings.Repeat("* ", len(f)-from-1)+"*" }
	switch {
	case s == "0 * * * *":
		return true
	case len(f) == 6:
		return step(f[0], 59) && rest(1)
	case len(f) == 5 && f[0] == "0":
		return step(f[1], 23) && rest(2)
	case len(f) == 5:
		return step(f[0], 59) && rest(1)
	}
	return false
}

// FuzzShorthand (brief 6.2): never panics, never overflows; a result is a valid cron text or a
// refusal, and the text is kept as Old.
func FuzzShorthand(f *testing.F) {
	for _, tc := range scheduleCases() {
		f.Add(tc.in)
	}
	f.Add("999999 seconds")
	f.Add("every 999999m")
	w := DefaultScheduleWords()
	f.Fuzz(func(t *testing.T, in string) {
		c := w.ConvertSchedule(in)
		if c.Old != in || c.Converted != (c.New != "") {
			t.Fatalf("%q: %+v", in, c)
		}
		if c.Converted && !validCron(c.New) {
			t.Fatalf("%q converted to %q, no valid cron text", in, c.New)
		}
		if c.PythonRan != "" && !validCron(c.PythonRan) && c.PythonRan != "* * * * *" && c.PythonRan != "*/1 * * * * *" {
			t.Fatalf("%q: python_ran %q", in, c.PythonRan)
		}
		old := ScheduleNotice("speedtest.schedule_cron", c, "0 * * * *").Params["old"]
		if len(old) > maxShownBytes || strings.ContainsFunc(old, mustEscape) || !utf8.ValidString(old) {
			t.Fatalf("%q: shown as %q", in, old)
		}
	})
}
