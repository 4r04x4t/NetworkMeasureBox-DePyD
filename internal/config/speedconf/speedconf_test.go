package speedconf

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

// defaultsOf is a read of nothing: the state missing.
func defaultsOf(t *testing.T) Settings {
	t.Helper()
	return Read(Source{Folder: filepath.Join(t.TempDir(), "none"), Owner: me()})
}

// SPD1-R5, R7: every key has its schema default when there is no file or no folder; the state is
// missing and nothing is reported.
func TestMissingGivesDefaults(t *testing.T) {
	s := defaultsOf(t)
	if s.State != StateMissing || len(s.Issues) != 0 {
		t.Fatalf("state %s issues %v", s.State, s.Issues)
	}
	want := Iperf{TargetPort: 5201, ServerPort: 5201, Duration: 10, Parallel: 4, Protocol: schema.IperfProtocolTCP,
		AutoDirection: schema.IperfAutoDirectionBoth}
	if !reflect.DeepEqual(s.Iperf, want) {
		t.Errorf("iperf %+v", s.Iperf)
	}
	if !reflect.DeepEqual(s.Speedtest, defaultSpeedtest()) {
		t.Errorf("speedtest %+v", s.Speedtest)
	}
	dc := s.DataCap
	if dc.Period != schema.DataCapPeriodMonth || dc.ResetDay != 1 || dc.WiredMB.Set || dc.LAGMB.Set || dc.DecisionWifi != "" ||
		len(dc.ByType) != 0 {
		t.Errorf("data_cap %+v", dc)
	}
	src := confDir(t, "")
	if s := Read(src); s.State != StateMissing {
		t.Errorf("folder without the file: %s", s.State)
	}
}

const fullFile = `# NMB settings
[iperf]
enabled = yes
automated_enabled: TRUE
target_host = IPerf.Example.TEST
target_port = 5202
duration = 30
parallel = 8
protocol = UDP
reverse = on
bidir = 0
auto_direction = upload
extra_servers = 192.0.2.10:5201, [2001:db8::1]:5201; iperf.test
schedule_cron = 0 * * * *
server_enabled = false
server_port = 5300

[speedtest]
iperf3_interval_min = 120
ookla_interval_min = 90
cloudflare_interval_min = 0
fastcom_interval_min = 30
rtr_interval_min = 15
daily_data_limit_mb = 512.5
schedule_mode = Manual
schedule_quiet = 23:30-06:15
schedule_jitter_pct = 25

[data_cap]
period = day
reset_day = 15
wired_mb = 0
wifi_mb = 2048
usb_mb =
lag_mb = 100000000
decision_wired = unlimited
decision_wifi = CAP
decision_usb =
by_type = {"fwa":500,"xdsl":1000}
`

// SPD1-R5: every key of the reader is read and typed (any case for words, canonical lower case
// out), and keys of other readers in the same sections are left alone without an issue.
func TestReadsEveryKey(t *testing.T) {
	s := Read(confDir(t, fullFile))
	if s.State != StateOK || len(s.Issues) != 0 {
		t.Fatalf("state %s issues %+v", s.State, s.Issues)
	}
	want := Iperf{Enabled: true, AutomatedEnabled: true, Reverse: true, TargetHost: "iperf.example.test", TargetPort: 5202,
		ServerPort: 5300, Duration: 30, Parallel: 8, Protocol: schema.IperfProtocolUDP, AutoDirection: schema.IperfAutoDirectionUpload,
		ExtraServers: []string{"192.0.2.10:5201", "[2001:db8::1]:5201", "iperf.test"}}
	if !reflect.DeepEqual(s.Iperf, want) {
		t.Errorf("iperf %+v", s.Iperf)
	}
	wantST := defaultSpeedtest()
	wantST.Iperf3IntervalMin, wantST.OoklaIntervalMin, wantST.FastcomIntervalMin, wantST.RTRIntervalMin = 120, 90, 30, 15
	wantST.DailyDataLimitMB, wantST.ScheduleMode, wantST.ScheduleJitterPct = 512.5, schema.SpeedtestScheduleModeManual, 25
	wantST.ScheduleQuiet = Window{Set: true, Start: 23*60 + 30, End: 6*60 + 15}
	if !reflect.DeepEqual(s.Speedtest, wantST) {
		t.Errorf("speedtest %+v", s.Speedtest)
	}
	dc := s.DataCap
	if dc.Period != schema.DataCapPeriodDay || dc.ResetDay != 15 || dc.WiredMB.Set || dc.WifiMB != (schema.OptInt{Value: 2048, Set: true}) ||
		dc.USBMB.Set || dc.LAGMB != (schema.OptInt{Value: 100000000, Set: true}) || dc.DecisionWired != "unlimited" ||
		dc.DecisionWifi != "cap" || dc.DecisionUSB != "" || !reflect.DeepEqual(dc.ByType, map[string]int64{"fwa": 500, "xdsl": 1000}) {
		t.Errorf("data_cap %+v", dc)
	}
}

// SPD1-R7: an invalid value keeps the default and is one issue with its line and code, never
// the value; numbers are never clamped; the other keys are still read.
func TestInvalidValuesKeepDefaults(t *testing.T) {
	text := "[iperf]\nduration = 61\nparallel = 1_000\nport = 1\ntarget_port = 0\nprotocol = sctp\nenabled = maybe\n" +
		"target_host = -bad.test\nextra_servers = ok.test, bad_name, 192.0.2.1:0\nreverse = true\n" +
		"[speedtest]\ndaily_data_limit_mb = nan\niperf3_interval_min = ٣\nrtr_interval_min = +5\n" +
		"[data_cap]\nreset_day = 29\nwifi_mb = -3\nby_type = {\"fiber\":0}\ndecision_lag = maybe\n"
	s := Read(confDir(t, text))
	checkInvalidValues(t, s)
	checkInvalidIssues(t, s)
}

func checkInvalidValues(t *testing.T, s Settings) {
	t.Helper()
	d := defaultsOf(t)
	if s.Iperf.Duration != d.Iperf.Duration || s.Iperf.Parallel != 4 || s.Iperf.TargetPort != 5201 || s.Iperf.Protocol != "tcp" ||
		s.Iperf.Enabled || s.Iperf.TargetHost != "" || !s.Iperf.Reverse {
		t.Errorf("iperf %+v", s.Iperf)
	}
	if !reflect.DeepEqual(s.Iperf.ExtraServers, []string{"ok.test"}) {
		t.Errorf("extra_servers %v (unknown items are dropped)", s.Iperf.ExtraServers)
	}
	checkInvalidOthers(t, s)
}

func checkInvalidOthers(t *testing.T, s Settings) {
	t.Helper()
	if s.Speedtest.DailyDataLimitMB != 0 || s.Speedtest.Iperf3IntervalMin != 60 || s.Speedtest.RTRIntervalMin != 5 {
		t.Errorf("speedtest %+v", s.Speedtest)
	}
	if s.DataCap.ResetDay != 1 || s.DataCap.WifiMB.Set || len(s.DataCap.ByType) != 0 || s.DataCap.DecisionLAG != "" {
		t.Errorf("data_cap %+v", s.DataCap)
	}
}

func checkInvalidIssues(t *testing.T, s Settings) {
	t.Helper()
	for key, code := range map[string]string{"duration": "range", "parallel": "type", "target_port": "range", "protocol": "enum",
		"enabled": "type", "target_host": "type", "daily_data_limit_mb": "type", "iperf3_interval_min": "type",
		"reset_day": "range", "wifi_mb": "range", "by_type": "range", "decision_lag": "enum", "port": CodeUnknownKey} {
		if !hasIssue(s.Issues, key, code) {
			t.Errorf("no issue %s %s in %+v", key, code, s.Issues)
		}
	}
	if !hasIssue(s.Issues, "extra_servers", CodeItemDropped) {
		t.Errorf("no item_dropped for extra_servers: %+v", s.Issues)
	}
	for _, i := range s.Issues {
		if i.Line == 0 && i.Code != CodeNoRow {
			t.Errorf("issue without a line: %+v", i)
		}
	}
}

// SPD1-R6: the dialect of F-04a 3.2.
func TestDialect(t *testing.T) {
	text := "\xef\xbb\xbfjunk before\r\n[iperf] ; comment\r\n  # indented comment\nduration = 20\nduration = 25\n" +
		"parallel = 2\n  3\n[Iperf]\nreverse = true\n[DEFAULT]\nbidir = true\n[iperf]\nbidir: true\nnovalue\n= 5\n" +
		"[]\nenabled = true\n[ iperf ]\nreverse = true\n[speedtest]\nrtr_interval_min = 7 # note\n" +
		"[data_cap]\nperiod = day\n" + strings.Repeat("x", maxLineBytes+1) + "\nreset_day = \xff\nusb_mb = 9\n"
	s := Read(confDir(t, text))
	if s.Iperf.Duration != 25 || s.Iperf.Parallel != 4 || s.Iperf.Reverse || !s.Iperf.Bidir || !s.Iperf.Enabled {
		t.Errorf("iperf %+v", s.Iperf)
	}
	if s.Speedtest.RTRIntervalMin != 0 || s.DataCap.Period != "day" || s.DataCap.ResetDay != 1 || s.DataCap.USBMB.Value != 9 {
		t.Errorf("speedtest %+v data_cap %+v", s.Speedtest, s.DataCap)
	}
	for key, code := range map[string]string{"": CodeHeaderTrailingText, "duration": CodeDuplicateKey, "parallel": CodeMultiline,
		"rtr_interval_min": "type"} {
		if !hasIssue(s.Issues, key, code) {
			t.Errorf("no issue %q %s in %+v", key, code, s.Issues)
		}
	}
	for _, code := range []string{CodeLineTooLong, CodeEncoding, CodeIgnoredLine} {
		if !hasIssue(s.Issues, "", code) {
			t.Errorf("no issue %s in %+v", code, s.Issues)
		}
	}
}

// SPD1-R7: a link, a file writable by others, a file of another owner, a folder writable by
// others and an oversized file are unreadable: defaults, the reason named, no value read.
func TestUnreadable(t *testing.T) {
	cases := map[string]func(t *testing.T, src *Source){
		"symlink": func(t *testing.T, src *Source) {
			target := filepath.Join(t.TempDir(), "real.conf")
			if err := os.WriteFile(target, []byte("[iperf]\nduration = 30\n"), 0o644); err != nil { // #nosec G306 -- test file
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(src.Folder, FileName)); err != nil {
				t.Fatal(err)
			}
		},
		"others_write": func(t *testing.T, src *Source) { writeConf(t, src.Folder, "[iperf]\nduration = 30\n", 0o666) },
		"group_write":  func(t *testing.T, src *Source) { writeConf(t, src.Folder, "[iperf]\nduration = 30\n", 0o664) },
		"owner": func(t *testing.T, src *Source) {
			writeConf(t, src.Folder, "[iperf]\nduration = 30\n", 0o644)
			src.Owner = me() + 1
		},
		"folder": func(t *testing.T, src *Source) {
			writeConf(t, src.Folder, "[iperf]\nduration = 30\n", 0o644)
			if err := os.Chmod(src.Folder, 0o777); err != nil { // #nosec G302 -- the refused case
				t.Fatal(err)
			}
		},
		"oversized": func(t *testing.T, src *Source) {
			writeConf(t, src.Folder, "[iperf]\nduration = 30\n"+strings.Repeat("#\n", maxFileBytes/2), 0o644)
		},
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			src := confDir(t, "")
			prep(t, &src)
			s := Read(src)
			if s.State != StateUnreadable || s.Reason == "" || s.Iperf.Duration != 10 {
				t.Fatalf("state %s reason %q duration %d", s.State, s.Reason, s.Iperf.Duration)
			}
		})
	}
}

// SPD1-R5: every key of the table has a schema row and a default that parses (a renamed key
// would leave its field at zero with CodeNoRow).
func TestFieldTableMatchesSchema(t *testing.T) {
	tb := table(t)
	for _, f := range fieldTable(nil) {
		k, ok := tb.Lookup(f.name)
		if !ok || k.Status != schema.StatusActive {
			t.Errorf("%s: no active row", f.name)
			continue
		}
		var s Settings
		text, _ := k.Effective()
		if _, err := f.apply(&s, text, k); err != nil {
			t.Errorf("%s: default %q: %v", f.name, text, err)
		}
	}
	if s := defaultsOf(t); hasIssue(s.Issues, "", CodeNoRow) {
		t.Errorf("issues %+v", s.Issues)
	}
}

// SPD1-R5: the reader never writes: the folder's entries and the file's bytes are unchanged.
func TestReadWritesNothing(t *testing.T) {
	src := confDir(t, fullFile)
	before, _ := os.ReadDir(src.Folder)
	_ = Read(src)
	after, _ := os.ReadDir(src.Folder)
	data, _ := os.ReadFile(filepath.Join(src.Folder, FileName))
	if len(before) != len(after) || string(data) != fullFile {
		t.Fatal("the folder or the file changed")
	}
}

// SPD1-R7 (round 2, F7): the cost of a file at the 1 MiB limit is bounded: the file is read as a
// stream (one 64 KiB line buffer) and only the speed keys' values are kept, so the read allocates
// less than 512 KiB in all (measured: about 128 KiB for 1 MiB).
func TestReadCostAtTheLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("[iperf]\nduration = 30\n[web]\n")
	line := "key = " + strings.Repeat("v", 120) + "\n"
	for b.Len()+len(line) < maxFileBytes {
		b.WriteString(line)
	}
	src := confDir(t, b.String())
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s := Read(src)
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("a %d-byte file: %d bytes allocated, %d allocations", b.Len(), alloc, after.Mallocs-before.Mallocs)
	if s.State != StateOK || s.Iperf.Duration != 30 || alloc > 512<<10 {
		t.Fatalf("state %s duration %d, %d bytes allocated", s.State, s.Iperf.Duration, alloc)
	}
}

// SPD1-R7 (round 3, N3): extra_servers keeps its first 8 valid items; invalid items and those
// after the 8th are dropped with one issue (keys.json unknown_items drop, O-F04-149).
func TestExtraServersDropped(t *testing.T) {
	var items []string
	for i := 1; i <= 9; i++ {
		items = append(items, "s"+strconv.Itoa(i)+".test")
	}
	items = append(items[:2], append([]string{"bad_name"}, items[2:]...)...)
	s := Read(confDir(t, "[iperf]\nextra_servers = "+strings.Join(items, ", ")+"\n"))
	want := []string{"s1.test", "s2.test", "s3.test", "s4.test", "s5.test", "s6.test", "s7.test", "s8.test"}
	if !reflect.DeepEqual(s.Iperf.ExtraServers, want) {
		t.Fatalf("extra_servers %v", s.Iperf.ExtraServers)
	}
	n := 0
	for _, i := range s.Issues {
		if i.Key == "extra_servers" {
			n++
			if i.Code != CodeItemDropped {
				t.Errorf("issue %+v", i)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d issues for extra_servers: %+v", n, s.Issues)
	}
}
