package routerd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/sandbox"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// speedBed is a bed whose daemon has the speed foundation: settings in a folder of the test and a
// stick folder (mounted when stick is true) holding rows an earlier run wrote.
func speedBed(t *testing.T, rows int, stick bool) *bed {
	t.Helper()
	b := newBed(t)
	conf := filepath.Join(t.TempDir(), "nmb")
	mkdirMode(t, conf, 0o755)
	writeFile(t, filepath.Join(conf, speedconf.FileName), "[data_cap]\nperiod = day\nbogus = 1\n", 0o644)
	data := filepath.Join(t.TempDir(), "nmb")
	mkdirMode(t, data, 0o700)
	open := func() (*statefile.Dir, error) {
		if !stick {
			return nil, speedstore.ErrNotMounted
		}
		return statefile.OpenRoot("DATA", data, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
	}
	rule := statefile.FileRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o600}
	b.speed = SpeedDeps{Enabled: true, Stick: open, StickRule: rule,
		Config:    func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: conf, Owner: b.uid}) },
		Listening: func() (int, error) { return 0, nil }}
	if rows > 0 {
		seedRows(t, b, open, rule, rows)
	}
	return b
}

// seedRows appends n rows to the bed's stick through the store, as an earlier run would.
func seedRows(t *testing.T, b *bed, open func() (*statefile.Dir, error), rule statefile.FileRule, n int) {
	t.Helper()
	st, err := speedstore.Open(speedstore.Options{Clock: b.clk, Stick: open, StickRule: rule})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	server, text := "speed.\u00e9.test", "a\x1b[31m reason" // texts a taken-over engine could have written
	for i := range n {
		row := speedstore.Row{TS: int64(1000 + i), Trigger: "manual", Status: "ok", Engine: "iperf3", ServerName: &server, Error: &text}
		if _, err := st.Append(row); err != nil {
			t.Fatal(err)
		}
	}
	if st.Facts().ResultsStore != speedstore.PlaceUSB {
		t.Fatal("the seed did not reach the stick")
	}
}

// runResults runs the results client once against the bed.
func runResults(t *testing.T, b *bed) (code int, out, errOut string) {
	t.Helper()
	var o bytes.Buffer
	e := &syncBuf{}
	done := make(chan int, 1)
	go func() { done <- resultsBody(ResultsDeps{Clock: b.clk, Folder: b.folder(), Out: &o, Stderr: e}) }()
	select {
	case code = <-done:
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatal("the results client did not return")
	}
	return code, o.String(), e.String()
}

// SPD1-R18, R19: the daemon serves speed.results; nmbd --results prints every row, oldest first,
// as printable ASCII JSON lines over several pages; the status record shows where the rows and
// the counters are, that the counters reset at boot, and the settings' state.
func TestResultsThroughTheDaemon(t *testing.T) {
	b := speedBed(t, speedstore.MaxPageRows+20, true) // two pages
	done := b.start()
	code, out, errOut := runResults(t, b)
	if code != ExitOK || errOut != "" {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != speedstore.MaxPageRows+20 {
		t.Fatalf("%d rows printed", len(lines))
	}
	for i, line := range lines {
		checkResultLine(t, i, line)
	}
	d := b.record().details()
	for k, v := range map[string]any{"results_store": "usb", "usage_store": "usb", "usage_reset_at_boot": false,
		"results_lost_at_restart": false, "speed_config": "ok", "speed_config_issues": 1.0, "listening_sockets": 0.0} {
		if d[k] != v {
			t.Errorf("details %s = %v, want %v (all %v)", k, d[k], v, d)
		}
	}
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// SPD1-R19: without a daemon the client says so on stderr and exits 1; nothing is written.
func TestResultsWithoutDaemon(t *testing.T) {
	b := speedBed(t, 0, false)
	code, out, errOut := runResults(t, b)
	if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "nmbd: "+codeResultsUnreachable) {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if es, _ := os.ReadDir(b.dir); len(es) != 0 {
		t.Fatalf("the client wrote into the run folder: %v", es)
	}
}

// SPD1-R18 (D9): a caller that is not the root component may not read the rows.
func TestResultsOnlyForRoot(t *testing.T) {
	b := speedBed(t, 1, true)
	d := b.deps()
	d.Peers = PeerTable{b.uid: Component}
	stopAfterStart := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	b.waitCount(lastStartLine, 1)
	code, out, errOut := runResults(t, b)
	if code != ExitFailure || out != "" || !strings.Contains(errOut, "refused") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	b.stop(stopAfterStart, syscall.SIGTERM)
}

// SPD1-R19: the escape keeps the JSON's meaning and leaves only printable ASCII.
func TestASCIIJSON(t *testing.T) {
	in := []byte(`{"a":"é\u001b` + "\x7f" + `😀"}`)
	got := string(asciiJSON(in))
	if got != `{"a":"\u00e9\u001b\u007f\ud83d\ude00"}` {
		t.Fatalf("%s", got)
	}
	var back map[string]string
	if err := json.Unmarshal([]byte(got), &back); err != nil || back["a"] != "é\x1b\x7f😀" {
		t.Fatalf("%v %q", err, back["a"])
	}
}

// SPD1-R19: --results is entered with the proof only, as --status: the zero proof is refused
// with the one line and nothing of the run folder is touched.
func TestResultsRefusesTheZeroProof(t *testing.T) {
	b := speedBed(t, 1, true)
	ops := newRecOps()
	f := b.folder()
	f.Ops = ops
	var out strings.Builder
	errOut := &syncBuf{}
	if code := Results(sandbox.Proof{}, ResultsDeps{Clock: b.clk, Folder: f, Out: &out, Stderr: errOut}); code != ExitFailure ||
		out.String() != "" || errOut.String() != zeroProofLine {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	if len(ops.roots) != 0 || len(ops.names) != 0 {
		t.Fatalf("the client touched the run folder: %v %v", ops.roots, ops.names)
	}
}

// checkResultLine: printable ASCII, a row of the seeded texts, ids from 1.
func checkResultLine(t *testing.T, i int, line string) {
	t.Helper()
	for j := 0; j < len(line); j++ {
		if line[j] < 0x20 || line[j] > 0x7e {
			t.Fatalf("line %d has byte %#x", i, line[j])
		}
	}
	var row speedstore.Row
	if err := json.Unmarshal([]byte(line), &row); err != nil || row.ServerName == nil || *row.ServerName != "speed.\u00e9.test" ||
		row.Error == nil || *row.Error != "a\uFFFD[31m reason" {
		t.Fatalf("line %d %q: %v", i, line, err)
	}
	if row.ID != int64(i+1) {
		t.Fatalf("line %d has id %d", i, row.ID)
	}
}

// SPD1-R14, R17 (round 2, F2): without the stick the speed foundation writes nothing into the run
// folder's tmpfs: after a run its names are those of a run without it; the record says the rows
// and the counters are in memory and lost at a restart, and --results prints nothing.
func TestSpeedLeavesTheRunFolderAlone(t *testing.T) {
	plain := newBed(t)
	if plain.runOnce() != ExitOK {
		t.Fatal("plain run")
	}
	b := speedBed(t, 0, false)
	done := b.start()
	d := b.record().details()
	for k, v := range map[string]any{"results_store": "memory", "usage_store": "memory", "usage_reset_at_boot": true,
		"results_lost_at_restart": true} {
		if d[k] != v {
			t.Errorf("details %s = %v, want %v", k, d[k], v)
		}
	}
	if code, out, _ := runResults(t, b); code != ExitOK || out != "" {
		t.Errorf("--results: exit %d, out %q", code, out)
	}
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
	if got, want := entryNames(t, b.dir), entryNames(t, plain.dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("run folder %v, without the speed foundation %v", got, want)
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}
