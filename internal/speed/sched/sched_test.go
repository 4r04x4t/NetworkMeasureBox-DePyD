package sched

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func on() speedconf.Settings {
	var s speedconf.Settings
	s.Iperf.AutomatedEnabled = true
	s.Speedtest.ScheduleMode = schema.SpeedtestScheduleModeScheduled
	s.Speedtest.Iperf3IntervalMin = 90
	s.Speedtest.ScheduleJitterPct = 10
	return s
}

// M04B-R1, R2 (KF-0284, KF-0221): the states the settings give; a refused value of a schedule
// key refuses the schedule and names the key, whatever the other keys say.
func TestConfigOf(t *testing.T) {
	issue := func(section, key, code string) func(*speedconf.Settings) {
		return func(s *speedconf.Settings) {
			s.Issues = append(s.Issues, speedconf.Issue{Section: section, Key: key, Code: code})
		}
	}
	for name, c := range map[string]struct {
		edit    func(*speedconf.Settings)
		servers int
		state   string
		key     string
	}{
		"on with a server":      {func(*speedconf.Settings) {}, 1, StateWaiting, ""},
		"the default: off":      {func(s *speedconf.Settings) { s.Iperf.AutomatedEnabled = false }, 1, StateOff, ""},
		"manual mode":           {func(s *speedconf.Settings) { s.Speedtest.ScheduleMode = schema.SpeedtestScheduleModeManual }, 1, StateManual, ""},
		"a mode that is none":   {func(s *speedconf.Settings) { s.Speedtest.ScheduleMode = "" }, 1, StateManual, ""},
		"no server":             {func(*speedconf.Settings) {}, 0, StateNotConfigured, ""},
		"off wins over manual":  {func(s *speedconf.Settings) { s.Iperf.AutomatedEnabled, s.Speedtest.ScheduleMode = false, "manual" }, 0, StateOff, ""},
		"bad window":            {issue("speedtest", "schedule_quiet", "type"), 1, StateRefused, "speedtest.schedule_quiet"},
		"bad jitter":            {issue("speedtest", "schedule_jitter_pct", "range"), 1, StateRefused, "speedtest.schedule_jitter_pct"},
		"bad interval":          {issue("speedtest", "iperf3_interval_min", "range"), 1, StateRefused, "speedtest.iperf3_interval_min"},
		"bad mode":              {issue("speedtest", "schedule_mode", "enum"), 1, StateRefused, "speedtest.schedule_mode"},
		"bad switch":            {issue("iperf", "automated_enabled", "type"), 1, StateRefused, "iperf.automated_enabled"},
		"continued value":       {issue("speedtest", "schedule_quiet", "multiline"), 1, StateRefused, "speedtest.schedule_quiet"},
		"bad value, no server":  {issue("speedtest", "schedule_quiet", "range"), 0, StateRefused, "speedtest.schedule_quiet"},
		"duplicate key":         {issue("speedtest", "schedule_quiet", "duplicate_key"), 1, StateWaiting, ""},
		"another key's issue":   {issue("iperf", "duration", "range"), 1, StateWaiting, ""},
		"another section's key": {issue("data_cap", "schedule_quiet", "type"), 1, StateWaiting, ""},
		"unknown key":           {issue("speedtest", "schedule_quite", "unknown_key"), 1, StateWaiting, ""},
	} {
		s := on()
		c.edit(&s)
		got := ConfigOf(s, c.servers)
		if got.State != c.state || got.Key != c.key || got.Interval != 90*time.Minute || got.JitterPct != 10 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// readConf writes text as nmb.conf and reads it.
func readConf(t *testing.T, text string) speedconf.Settings {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "nmb")
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, speedconf.FileName), []byte(text), 0o644); err != nil { // #nosec G306 -- its mode
		t.Fatal(err)
	}
	s := speedconf.Read(speedconf.Source{Folder: dir, Owner: uint32(os.Getuid())}) // #nosec G115 -- a uid
	if s.State != speedconf.StateOK {
		t.Fatalf("settings %s %s", s.State, s.Reason)
	}
	return s
}

const confOn = "[iperf]\nautomated_enabled = yes\ntarget_host = 192.0.2.10\n[speedtest]\n"

// M04B-R1: the reader's file to the schedule: a mistyped window stops it; it never runs on the
// default the reader put in its place.
func TestConfigOfFile(t *testing.T) {
	read := func(text string) Config { return ConfigOf(readConf(t, text), 1) }
	if c := read(confOn + "schedule_quiet = 23:00-06:00\nschedule_jitter_pct = 0\niperf3_interval_min = 240\n"); c.State != StateWaiting ||
		!c.Quiet.Set || c.Quiet.Start != 1380 || c.JitterPct != 0 || c.Interval != 4*time.Hour || c.Issue != "" || c.Line != 0 {
		t.Errorf("a good file: %+v", c)
	}
	if c := read(confOn + "schedule_quiet = 23-6\n"); c.State != StateRefused || c.Key != "speedtest.schedule_quiet" || c.Issue != "type" || c.Line != 5 {
		t.Errorf("a mistyped window: %+v", c)
	}
	if c := read(confOn + "iperf3_interval_min = 0.5\n"); c.State != StateRefused || c.Key != "speedtest.iperf3_interval_min" {
		t.Errorf("a mistyped interval: %+v", c)
	}
	if c := read("[iperf]\ntarget_host = 192.0.2.10\n"); c.State != StateOff {
		t.Errorf("a server alone switches nothing on: %+v", c)
	}
}

// Round 2, F1: a line the dialect drops may have been a schedule key, and a section in another
// spelling is not read: each refuses the schedule with the reader's code and the line, instead
// of running on defaults. The cases are those of the independent check, and their kin.
func TestDroppedLinesRefuse(t *testing.T) {
	long := "schedule_quiet = " + strings.Repeat("2", 70<<10)
	for name, c := range map[string]struct {
		text, issue, key string
		line             int
	}{
		"a byte that is not UTF-8 inside the window":     {confOn + "schedule_quiet = 22:00\x9606:00\n", "encoding", "", 5},
		"a Latin-1 word after the window":                {confOn + "schedule_quiet = 22:00-06:00 \xe9jjel\n", "encoding", "", 5},
		"a key without its delimiter":                    {confOn + "schedule_mode manual\n", "ignored_line", "", 5},
		"a Latin-1 no-break space after manual":          {confOn + "schedule_mode = manual\xa0\n", "encoding", "", 5},
		"a Latin-1 no-break space after the interval":    {confOn + "iperf3_interval_min = 1440\xa0\n", "encoding", "", 5},
		"a value over 64 KiB":                            {confOn + long + "\n", "line_too_long", "", 5},
		"the section in another case":                    {"[iperf]\nautomated_enabled = yes\ntarget_host = 192.0.2.10\n[Speedtest]\nschedule_mode = manual\n", "section_name", "", 4},
		"the section with spaces in the brackets":        {"[ iperf ]\nautomated_enabled = no\n" + confOn, "section_name", "", 1},
		"the section in capitals":                        {confOn + "[DATA_CAP]\nwired_mb = 5\n", "section_name", "", 5},
		"a dropped line in a section of another reader":  {"[network]\nwan interface eth9\n" + confOn, "ignored_line", "", 2},
		"a bad byte in a section of another reader":      {"[web]\nname = \xff\n" + confOn, "encoding", "", 2},
		"a header that does not close":                   {"[speedtest\nschedule_mode = manual\n" + confOn, "ignored_line", "", 1},
		"a key before the first header":                  {"schedule_mode = manual\n" + confOn, "ignored_line", "", 1},
		"the header indented under a key":                {"[iperf]\nautomated_enabled = yes\ntarget_host = 192.0.2.10\n  [speedtest]\nschedule_mode = manual\n", "multiline", "iperf.target_host", 3},
		"the header indented under another reader's key": {"[iperf]\nautomated_enabled = yes\ntarget_host = 192.0.2.10\n[web]\nport = 80\n  [speedtest]\nschedule_mode = manual\n", "ignored_line", "", 6},
		"a schedule key indented under another key":      {"[iperf]\nautomated_enabled = yes\ntarget_host = 192.0.2.10\n[speedtest]\ndaily_data_limit_mb = 5\n  schedule_mode = manual\n", "multiline", "speedtest.daily_data_limit_mb", 5},
		"a refused key wins over a dropped line":         {confOn + "schedule_mode manual\nschedule_jitter_pct = 99\n", "range", "speedtest.schedule_jitter_pct", 6},
	} {
		got := ConfigOf(readConf(t, c.text), 1)
		if got.State != StateRefused || got.Issue != c.issue || got.Key != c.key || got.Line != c.line {
			t.Errorf("%s: %+v, want refused by %s (key %q) at line %d", name, got, c.issue, c.key, c.line)
		}
	}
	// what does not refuse: text after a header's bracket, a key the reader does not know, a
	// comment, a blank line, a section of another reader, a continued value there
	fine := "# a comment\n\n[web]\nport = 80\ntitle = a\n  b\n" + confOn + "; another\nfuture_key = 1\n[data_cap] ; the caps\nperiod = day\n"
	if got := ConfigOf(readConf(t, fine), 1); got.State != StateWaiting {
		t.Errorf("a file with nothing dropped: %+v", got)
	}
}

// Round 2, F6: every issue is looked at: a duplicate or an unknown key before a refused one does
// not hide it.
func TestRefusedKeyAfterOtherIssues(t *testing.T) {
	s := on()
	s.Issues = []speedconf.Issue{{Section: "speedtest", Key: "schedule_quiet", Line: 3, Code: "duplicate_key"},
		{Section: "speedtest", Key: "bogus", Line: 4, Code: "unknown_key"}, {Section: "iperf", Key: "duration", Line: 5, Code: "range"},
		{Section: "speedtest", Key: "schedule_quiet", Line: 9, Code: "type"}}
	if c := ConfigOf(s, 1); c.State != StateRefused || c.Key != "speedtest.schedule_quiet" || c.Issue != "type" || c.Line != 9 {
		t.Errorf("%+v", c)
	}
	s.Issues = s.Issues[:3]
	if c := ConfigOf(s, 1); c.State != StateWaiting {
		t.Errorf("issues that refuse nothing: %+v", c)
	}
	s.Lost = &speedconf.Issue{Section: "web", Line: 2, Code: "encoding"}
	if c := ConfigOf(s, 1); c.State != StateRefused || c.Key != "" || c.Issue != "encoding" || c.Line != 2 {
		t.Errorf("a dropped line: %+v", c)
	}
}

func TestHoldOf(t *testing.T) {
	for in, want := range map[string]Hold{"line_down": HoldLineDown, "cap_reached": HoldCapReached, "metered_undecided": HoldMetered,
		"dns_failed": HoldOther, "": HoldOther, "cycle_time": HoldOther} {
		if got := HoldOf(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	seen := map[Hold]bool{}
	for _, h := range Holds() {
		if seen[h] || h == HoldNone || HoldOf(string(h)) != h {
			t.Errorf("hold %q", h)
		}
		seen[h] = true
	}
}

func TestIntervalOf(t *testing.T) {
	for in, want := range map[int64]time.Duration{0: time.Hour, 1: time.Minute, 60: time.Hour, 10080: 168 * time.Hour, -5: time.Hour, 10081: time.Hour} {
		if got := IntervalOf(in); got != want {
			t.Errorf("%d: %v", in, got)
		}
	}
}

// M04B-R4: the jitter is FNV-1a (checked against hash/fnv) of the boot id and the counter, never
// negative, at most interval x pct / 100, the same for the same input, and it spreads.
func TestJitter(t *testing.T) {
	const boot = "0a1b2c3d"
	seen := map[time.Duration]bool{}
	for n := range uint64(2000) {
		got := Jitter(boot, n, time.Hour, 10)
		h := fnv.New64a()
		_, _ = h.Write([]byte(boot))
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], n)
		_, _ = h.Write(b[:])
		if want := time.Duration(h.Sum64()%361) * time.Second; got != want || got < 0 || got > 6*time.Minute {
			t.Fatalf("n %d: %v, hash/fnv says %v", n, got, want)
		}
		if got != Jitter(boot, n, time.Hour, 10) {
			t.Fatalf("n %d: not the same twice", n)
		}
		seen[got] = true
	}
	if len(seen) < 300 { // 361 possible values, 2000 draws
		t.Errorf("only %d different delays", len(seen))
	}
	for name, got := range map[string]time.Duration{"0 %": Jitter(boot, 3, time.Hour, 0), "negative %": Jitter(boot, 3, time.Hour, -4),
		"no interval": Jitter(boot, 3, 0, 10), "a span below 1 s": Jitter(boot, 3, time.Minute, 1)} {
		if got != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
	if Jitter(boot, 5, 24*time.Hour, 90) != Jitter(boot, 5, 24*time.Hour, 50) || Jitter(boot, 5, 24*time.Hour, 50) > 12*time.Hour {
		t.Error("a percentage above 50 is not taken as 50")
	}
}

// M04B-R11: one full interval after a start; shortened only on a fresh boot with a known run.
func TestFirstWait(t *testing.T) {
	const h = time.Hour
	for name, c := range map[string]struct {
		interval time.Duration
		s        Start
		want     time.Duration
	}{
		"nothing known":          {h, Start{}, h},
		"late start, old run":    {h, Start{AgeKnown: true, Age: 5 * h}, h},
		"fresh, no run":          {h, Start{Fresh: true}, h},
		"fresh, run 50 min ago":  {h, Start{Fresh: true, AgeKnown: true, Age: 50 * time.Minute}, 10 * time.Minute},
		"fresh, run 55 min ago":  {h, Start{Fresh: true, AgeKnown: true, Age: 55 * time.Minute}, 10 * time.Minute},
		"fresh, run 20 min ago":  {h, Start{Fresh: true, AgeKnown: true, Age: 20 * time.Minute}, 40 * time.Minute},
		"fresh, run long ago":    {h, Start{Fresh: true, AgeKnown: true, Age: 100 * h}, 10 * time.Minute},
		"fresh, run now":         {h, Start{Fresh: true, AgeKnown: true}, h},
		"fresh, negative age":    {h, Start{Fresh: true, AgeKnown: true, Age: -time.Minute}, h},
		"fresh, 5 min interval":  {5 * time.Minute, Start{Fresh: true, AgeKnown: true, Age: h}, 5 * time.Minute},
		"fresh, 1 week interval": {168 * h, Start{Fresh: true, AgeKnown: true, Age: 24 * h}, 144 * h},
	} {
		if got := FirstWait(c.interval, c.s); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if Retry(time.Hour) != Recheck || Retry(time.Minute) != time.Minute || Retry(0) != Recheck {
		t.Error("Retry")
	}
}

type waitIn struct {
	Boot      string
	N         uint64
	IntervalS int64 `json:"interval_s"`
	JitterPct int   `json:"jitter_pct"`
	Start     struct {
		Fresh    bool
		AgeKnown bool  `json:"age_known"`
		AgeS     int64 `json:"age_s"`
	}
}

type holdIn struct {
	Line, Quiet  string
	Busy, Synced bool
	Minute       int
}

// vectors reads one vector file of spec/vectors/speed.
func vectors[In, Out any](t *testing.T, name, op string, least int) []struct {
	ID     string
	Input  In
	Expect struct{ Output Out }
} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "speed", name)) // #nosec G304 -- a vector file of the repository, named by the test
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID     string
			Input  In
			Expect struct{ Output Out }
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "speed" || vf.Op != op || len(vf.Vectors) < least {
		t.Fatalf("vector file %s: %v (%d vectors)", name, err, len(vf.Vectors))
	}
	return vf.Vectors
}

// The vectors of spec/vectors/speed/schedule-wait.json (M04B-R3, R4, R11): their answers were
// worked out by a second implementation (docs/briefs/M-04b-notes.md).
func TestWaitVectors(t *testing.T) {
	type out struct {
		JitterS int64 `json:"jitter_s"`
		WaitS   int64 `json:"wait_s"`
	}
	for _, v := range vectors[waitIn, out](t, "schedule-wait.json", "schedule_wait", 20) {
		in := v.Input
		interval := time.Duration(in.IntervalS) * time.Second
		base := interval
		if in.N == 0 {
			base = FirstWait(interval, Start{Fresh: in.Start.Fresh, AgeKnown: in.Start.AgeKnown, Age: time.Duration(in.Start.AgeS) * time.Second})
		}
		j := Jitter(in.Boot, in.N, interval, in.JitterPct)
		if want := v.Expect.Output; j != time.Duration(want.JitterS)*time.Second || base+j != time.Duration(want.WaitS)*time.Second {
			t.Errorf("%s: jitter %v wait %v, want %+v", v.ID, j, base+j, want)
		}
	}
}

// The vectors of spec/vectors/speed/schedule-hold.json (M04B-R5, R6, R9, R16; KF-0159, KF-0175).
func TestHoldVectors(t *testing.T) {
	type out struct {
		Hold string
		Row  bool
	}
	seen := map[Hold]bool{}
	for _, v := range vectors[holdIn, out](t, "schedule-hold.json", "schedule_hold", 17) {
		in := v.Input
		w, err := speedconf.ParseWindow(in.Quiet)
		if err != nil {
			t.Fatalf("%s: window %q: %v", v.ID, in.Quiet, err)
		}
		got := Judge(Config{State: StateWaiting, Quiet: w}, Inputs{Line: in.Line, Busy: in.Busy, Synced: in.Synced, Minute: in.Minute})
		if string(got) != v.Expect.Output.Hold || got.Row() != v.Expect.Output.Row {
			t.Errorf("%s: %q row %v, want %+v", v.ID, got, got.Row(), v.Expect.Output)
		}
		seen[got] = true
	}
	holds := Holds()
	for _, h := range holds[:6] { // the holds Judge gives; the others are a job's reasons
		if !seen[h] {
			t.Errorf("no vector answers %s", h)
		}
	}
}

// M04B-R5: only "up" lets a test start.
func TestJudgeLine(t *testing.T) {
	for line, want := range map[string]Hold{"up": HoldNone, "down": HoldLineDown, "losing": HoldLineLosing, "unknown": HoldLineUnknown,
		"": HoldLineUnknown, "Up": HoldLineUnknown, "up ": HoldLineUnknown} {
		if got := JudgeLine(line); got != want {
			t.Errorf("%q: %q", line, got)
		}
	}
}

// M04B-R18: the decision allocates nothing.
func TestDecideAllocatesNothing(t *testing.T) {
	c := Config{State: StateWaiting, Interval: time.Hour, JitterPct: 10, Quiet: speedconf.Window{Set: true, Start: 60, End: 120}}
	in := Inputs{Line: "up", Synced: true, Minute: 30}
	var sink time.Duration
	if n := testing.AllocsPerRun(200, func() {
		if Judge(c, in) == HoldNone {
			sink += Jitter("0a1b2c3d", 7, c.Interval, c.JitterPct) + FirstWait(c.Interval, Start{Fresh: true}) + Retry(c.Interval)
		}
	}); n != 0 || sink == 0 {
		t.Errorf("%v allocations per decision", n)
	}
}

func TestMinuteOf(t *testing.T) {
	if got := MinuteOf(time.Date(2026, 11, 26, 23, 59, 58, 0, time.UTC)); got != 1439 {
		t.Errorf("%d", got)
	}
}
