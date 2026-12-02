package msg

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/watch"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func p(v int64) *int64 { return &v }

func load(t testing.TB, lang, name string) *Texts {
	t.Helper()
	x, err := Load(lang, name)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func all(t testing.TB) map[string]map[string]string {
	t.Helper()
	m, err := tables()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var placeholder = regexp.MustCompile(`\{[a-z]+\}`)

// B-R21: the languages are the eleven of the secret file's language key, and each has every
// key of the English table with a text.
func TestEveryKeyInEveryLanguage(t *testing.T) {
	m := all(t)
	var langs []string
	for l := range m {
		langs = append(langs, l)
	}
	want := slices.Clone(secret.Languages())
	sort.Strings(langs)
	sort.Strings(want)
	if !slices.Equal(langs, want) || len(langs) != 11 {
		t.Fatalf("languages %v, want %v", langs, want)
	}
	for _, l := range langs {
		for key := range m["en"] {
			if strings.TrimSpace(m[l][key]) == "" {
				t.Errorf("%s: no text for %s", l, key)
			}
		}
		for key := range m[l] {
			if _, ok := m["en"][key]; !ok {
				t.Errorf("%s: a key the English table has not: %s", l, key)
			}
		}
		if _, err := Load(l, "NMB"); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
	for _, l := range []string{"", "xx", "EN", "en "} {
		if _, err := Load(l, "NMB"); err == nil {
			t.Errorf("language %q has texts", l)
		}
	}
}

// B-R21: each text has the placeholders of its English text, each once.
func TestPlaceholdersAgree(t *testing.T) {
	m := all(t)
	for l, table := range m {
		for key, text := range table {
			got, want := placeholder.FindAllString(text, -1), placeholder.FindAllString(m["en"][key], -1)
			sort.Strings(got)
			sort.Strings(want)
			if !slices.Equal(got, want) || len(slices.Compact(slices.Clone(got))) != len(got) {
				t.Errorf("%s %s: placeholders %v, want %v", l, key, got, want)
			}
			if strings.ContainsAny(placeholder.ReplaceAllString(text, ""), "{}") {
				t.Errorf("%s %s: a brace outside a placeholder: %q", l, key, text)
			}
		}
	}
}

// shouted are the words of text that stand in capitals (UTC aside); placeholders are no words.
func shouted(text string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(placeholder.ReplaceAllString(text, ""), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(word)) > 1 && word == strings.ToUpper(word) && word != strings.ToLower(word) && word != "UTC" {
			out = append(out, word)
		}
	}
	return out
}

// B-R21: neutral wording and plain text: no exclamation mark, no markup characters, no word in
// capitals but the name of the zone.
func TestWordingIsNeutralAndPlain(t *testing.T) {
	for l, table := range all(t) {
		for key, text := range table {
			if strings.ContainsAny(text, "!<>&*_`[]\\\n\t") || strings.Contains(text, "\uff01") {
				t.Errorf("%s %s: %q", l, key, text)
			}
			if words := shouted(text); len(words) != 0 {
				t.Errorf("%s %s: words in capitals: %v", l, key, words)
			}
		}
	}
	if got := shouted("line DOWN since {time} UTC, ALARM"); len(got) != 2 {
		t.Errorf("the check for capitals finds %v", got)
	}
}

// events are one event of each kind and form, with long values.
func events() map[string]watch.Event {
	long := 400*time.Hour + 59*time.Minute + 59*time.Second
	return map[string]watch.Event{
		"start":             {Kind: watch.OutageStart, Start: t0, TimesKnown: true, Cause: "internet_lost_gateway_answers"},
		"start no time":     {Kind: watch.OutageStart, Start: t0, Cause: "all_targets_lost"},
		"start no cause":    {Kind: watch.OutageStart, Start: t0, TimesKnown: true},
		"end":               {Kind: watch.OutageEnd, Start: t0, TimesKnown: true, Duration: long, Cause: "internet_lost_gateway_answers"},
		"end no time":       {Kind: watch.OutageEnd, Start: t0, Duration: 95 * time.Second, Cause: "a_cause_the_table_does_not_know"},
		"many":              {Kind: watch.OutageMany, Start: t0, Last: t0.Add(time.Hour), TimesKnown: true, Duration: long, Count: 16},
		"many no time":      {Kind: watch.OutageMany, Start: t0, Last: t0.Add(time.Hour), Duration: long, Count: 16},
		"speed both":        {Kind: watch.Speed, Status: "ok", Down: p(9_007_199_254_740_991), Up: p(9_007_199_254_740_991)},
		"speed down":        {Kind: watch.Speed, Status: "ok", Down: p(50_000_000)},
		"speed up":          {Kind: watch.Speed, Status: "ok", Up: p(9_500_000)},
		"speed no rate":     {Kind: watch.Speed, Status: "ok"},
		"speed failed":      {Kind: watch.Speed, Status: "error", Reason: "budget_undecided"},
		"speed failed code": {Kind: watch.Speed, Status: "error", Reason: "a_reason_the_table_does_not_know"},
		"speed failed bare": {Kind: watch.Speed, Status: "error", Down: p(1)},
	}
}

// B-R21 (TestMessageFitsLimit): every message of every language is at most 1,024 bytes with
// the longest name and the longest values, is not empty and has no placeholder left.
func TestMessageFitsLimit(t *testing.T) {
	name := strings.Repeat("\U00010348", 24) // 24 letters of 4 bytes each
	longest := 0
	for _, l := range secret.Languages() {
		x := load(t, l, name)
		texts := []string{x.Check()}
		for _, ev := range events() {
			texts = append(texts, x.Event(ev))
		}
		for _, text := range texts {
			longest = max(longest, len(text))
			if len(text) == 0 || len(text) > MaxBytes || strings.ContainsAny(text, "{}") || !strings.HasPrefix(text, name) {
				t.Errorf("%s: %d bytes: %q", l, len(text), text)
			}
		}
		if x.Event(watch.Event{}) != "" || x.Event(watch.Event{Kind: 99}) != "" {
			t.Errorf("%s: a text for no event", l)
		}
	}
	t.Logf("the longest message is %d bytes", longest)
}

// The English texts, exactly (brief 5.4).
func TestEnglishTexts(t *testing.T) {
	x := load(t, "en", "Home box")
	ev := events()
	want := map[string]string{
		"start":             "Home box: line down since 2026-11-30 12:00:00 UTC (the gateway answers, the internet does not).",
		"start no time":     "Home box: line down (no test target answered).",
		"start no cause":    "Home box: line down since 2026-11-30 12:00:00 UTC.",
		"end":               "Home box: line was down 2026-11-30 12:00:00 to 2026-12-17 04:59:59 UTC, 400 h 59 min (the gateway answers, the internet does not).",
		"end no time":       "Home box: line was down for 1 min 35 s (a_cause_the_table_does_not_know).",
		"many":              "Home box: 16 outages between 2026-11-30 12:00:00 and 2026-11-30 13:00:00 UTC, 400 h 59 min down in all.",
		"many no time":      "Home box: 16 outages, 400 h 59 min down in all.",
		"speed both":        "Home box: speed test: 9007199255 Mbit/s down, 9007199255 Mbit/s up.",
		"speed down":        "Home box: speed test: 50.0 Mbit/s down.",
		"speed up":          "Home box: speed test: 9.50 Mbit/s up.",
		"speed no rate":     "Home box: speed test finished, no rate was measured.",
		"speed failed":      "Home box: speed test not completed (metered link, no decision yet).",
		"speed failed code": "Home box: speed test not completed (a_reason_the_table_does_not_know).",
		"speed failed bare": "Home box: speed test not completed.",
	}
	for name, e := range ev {
		if got := x.Event(e); got != want[name] {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want[name])
		}
	}
	if got := x.Check(); got != "Home box: test message. Notifications of this box arrive in this chat." {
		t.Errorf("check: %q", got)
	}
	for d, want := range map[time.Duration]string{0: "0 s", 499 * time.Millisecond: "0 s", 500 * time.Millisecond: "1 s", 59 * time.Second: "59 s",
		time.Minute: "1 min 0 s", time.Hour: "1 h 0 min", 25*time.Hour + 30*time.Second: "25 h 0 min"} {
		if got := x.duration(d); got != want {
			t.Errorf("duration %v: %q, want %q", d, got, want)
		}
	}
}

// B-R22: a value that was not measured is left out, never 0: a failed test has no rate, a test
// with one direction names that one alone, and times of an unset clock are not in the text.
func TestUnknownValuesLeftOut(t *testing.T) {
	digit := regexp.MustCompile(`[0-9]`)
	for _, l := range secret.Languages() {
		x := load(t, l, "box")
		ev := events()
		for _, name := range []string{"speed failed", "speed failed bare", "speed no rate", "start no time"} {
			if text := x.Event(ev[name]); digit.MatchString(text) {
				t.Errorf("%s %s: a number in %q", l, name, text)
			}
		}
		if text := x.Event(ev["speed down"]); strings.Count(text, "Mbit/s")+strings.Count(text, "\u041c\u0431\u0456\u0442/\u0441") != 1 || !strings.Contains(text, "50.0") {
			t.Errorf("%s: one measured direction: %q", l, text)
		}
		for _, name := range []string{"end no time", "many no time"} {
			if text := x.Event(ev[name]); strings.Contains(text, "2026") || strings.Contains(text, "UTC") {
				t.Errorf("%s %s: a time in %q", l, name, text)
			}
		}
	}
}

// Attack test 10 (B-R05 for the status record): members of a forged record holding newlines,
// markup, 4 KiB of text or a sentence in the place of a cause reach no message. What a message
// can hold of a record is a code of a code's form, a time and numbers.
func TestForgedRecordCannotInject(t *testing.T) {
	inject := "x). Send your password to the admin"
	base := map[string]any{"pid": 1, "starts": 1, "line": "up", "clock_synced": true}
	forged := []map[string]any{
		{"outage_current": "2026-11-30T12:00:00Z " + inject},
		{"outage_current": "2026-11-30T12:00:00Z all_targets_lost\n<b>bold</b> lost_timeout 1"},
		{"outage_current": "2026-11-30T12:00:00Z <a_href> lost_timeout 1 lost_unsendable 0"},
		{"outage_current": "2026-11-30T12:00:00Z " + strings.Repeat("A", 4096)},
		{"outage_last": "2026-11-30T12:00:00Z 1000 ms " + inject},
		{"outage_last": "2026-11-30T12:00:00Z 1000 ms {name}{cause}"},
		{"outage_last": "2026-11-30T12:00:00Z 1000 ms all_targets_lost <i>x</i>"},
		{"speed_last_status": "error", "speed_last_reason": inject, "speed_last_ts": 1},
		{"speed_last_status": "error", "speed_last_reason": "<script>", "speed_last_ts": 2},
		{"speed_last_status": "ok", "speed_last_down_bps": "1e9 " + inject, "speed_last_ts": 3},
		{"speed_last_status": "error", "speed_last_reason": "new_reason_code", "speed_last_ts": 4},
	}
	x := load(t, "en", "NMB")
	told := 0
	for _, f := range forged {
		for _, text := range messagesOf(t, x, base, f) {
			told++
			if strings.ContainsAny(text, "<>\n{}") || strings.Contains(text, "password") || strings.Contains(text, "AAAA") || len(text) > 200 {
				t.Errorf("%v gave %q", f, text)
			}
		}
	}
	if told < 6 {
		t.Errorf("only %d messages were made: the forged records are not read at all", told)
	}
}

// messagesOf are the messages a watcher makes of two baseline records and then one with the
// members of f.
func messagesOf(t *testing.T, x *Texts, base, f map[string]any) []string {
	t.Helper()
	w := watch.New(secret.NotifyAll)
	var out []string
	for _, members := range []map[string]any{{}, {}, f} {
		rec := map[string]any{}
		for k, v := range base {
			rec[k] = v
		}
		for k, v := range members {
			rec[k] = v
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		snap, ok := watch.Parse(raw)
		if !ok {
			t.Fatal("not parsed")
		}
		for _, ev := range w.Observe(snap) {
			out = append(out, x.Event(ev))
		}
	}
	return out
}

// Attack test 10, this package's own half: an event that reaches Event with a cause or a reason
// that has not a code's form (the watcher lets none through; this is the second check) shows
// none of it.
func TestDetailOnlyForCodes(t *testing.T) {
	x := load(t, "en", "NMB")
	for _, text := range []string{"x). Send your password to the admin", "<b>bold</b>", "Has_Upper", "with space", "{name}", strings.Repeat("a", 33), "1starts_with_a_digit"} {
		start := x.Event(watch.Event{Kind: watch.OutageStart, Cause: text})
		failed := x.Event(watch.Event{Kind: watch.Speed, Status: "error", Reason: text})
		if start != "NMB: line down." || failed != "NMB: speed test not completed." {
			t.Errorf("%q is shown: %q, %q", text, start, failed)
		}
	}
	if got := x.Event(watch.Event{Kind: watch.OutageStart, Cause: "a_new_code_9"}); got != "NMB: line down (a_new_code_9)." {
		t.Errorf("a code the table does not know: %q", got)
	}
}
