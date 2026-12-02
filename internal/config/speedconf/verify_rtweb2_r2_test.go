package speedconf

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// Verifier's tests of fix round 2 of package RT-WEB-2: the Reader (reader.go). Not the
// implementer's; copied in by fix round 3 from verify/RT-WEB-2 (345e883). Changed from the
// verifier's text: the test that showed answers sharing their slices is a check that they do
// not. For the gate's rules of test sources (function length, nesting, complexity, no skip
// without a tier) the two longest tests are cut into functions with the verifier's statements
// unchanged (switchOffChanges, checkSwitchOff, readUntil, wholeState), and a FIFO or a hard
// link that cannot be made fails the test instead of skipping it.

const verifyAll = webOn + "actions = all\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\nextra_servers = 192.0.2.11:5201\n"

// Shapes of root's file: for each the Reader answers what a fresh read answers, on the first read
// and on every later one, and a later read of an unchanged file does not parse it again (the
// hash of the stamp must be the sum the parse keeps, whatever the bytes are).
func TestVerifyR2ReaderOnOddFiles(t *testing.T) {
	long := strings.Repeat("x", maxLineBytes+10)
	for name, text := range map[string]string{
		"plain":                 verifyAll,
		"no final newline":      strings.TrimSuffix(verifyAll, "\n"),
		"CRLF":                  strings.ReplaceAll(verifyAll, "\n", "\r\n"),
		"one byte":              "#",
		"only a newline":        "\n",
		"NUL bytes":             verifyAll + "x = \x00\x00\n",
		"not UTF-8":             verifyAll + "# \xff\xfe\n",
		"a line over the limit": verifyAll + "# " + long + "\n[speedtest]\niperf3_interval_min = 30\n",
		"a long value":          webOn + "[iperf]\ntarget_host = " + long + "\n",
		"exactly the limit":     verifyAll + strings.Repeat("# 0123456789abcdef0123456789abcde\n", (maxFileBytes-len(verifyAll))/34) + strings.Repeat("#", (maxFileBytes-len(verifyAll))%34),
		"one over the limit":    verifyAll + strings.Repeat("# 0123456789abcdef0123456789abcde\n", (maxFileBytes-len(verifyAll))/34) + strings.Repeat("#", (maxFileBytes-len(verifyAll))%34+1),
		"continued value":       webOn + "actions = all\n  off\n",
		"bad actions word":      webOn + "actions = everything\n",
		"web off":               "[web]\nenabled = false\nactions = all\n",
	} {
		b := newReaderBed(t, text)
		b.override("[iperf]\nduration = 9\n")
		first := b.same(name + ", first read")
		for i := range 3 {
			if got := b.same(name + ", later read"); !reflect.DeepEqual(got, first) {
				t.Errorf("%s: read %d differs from the first", name, i+2)
			}
		}
		if raceEnabled {
			continue
		}
		if n := allocated(func() { b.r.Read() }); n > 4096 {
			t.Errorf("%s (%d B): a read of the unchanged file allocates %d bytes: it is parsed again", name, len(text), n)
		}
	}
}

// Root's switch-off is seen at the very next read however the file is changed: in place with the
// same size and times, by truncation, by a rename over it, by removing it; and a symlink, a
// folder or a FIFO in its place closes the actions and never hangs the read.
func TestVerifyR2ReaderSeesEverySwitchOff(t *testing.T) {
	for name, change := range switchOffChanges() {
		t.Run(name, func(t *testing.T) { checkSwitchOff(t, name, change) })
	}
}

// switchOffChanges are the ways root's file stops saying "all".
//
//nmb:allow-long one entry per way to change the file
func switchOffChanges() map[string]func(t *testing.T, b *readerBed) {
	off := strings.Replace(verifyAll, "actions = all", "actions = off", 1)
	path := func(b *readerBed) string { return filepath.Join(b.src.Folder, FileName) }
	return map[string]func(t *testing.T, b *readerBed){
		"in place, same size and times": func(t *testing.T, b *readerBed) { b.editInPlace(off) },
		"truncated to nothing": func(t *testing.T, b *readerBed) {
			if err := os.Truncate(path(b), 0); err != nil {
				t.Fatal(err)
			}
		},
		"truncated in the word": func(t *testing.T, b *readerBed) {
			if err := os.Truncate(path(b), int64(strings.Index(verifyAll, "actions = all")+len("actions = al"))); err != nil {
				t.Fatal(err)
			}
		},
		"renamed over": func(t *testing.T, b *readerBed) {
			tmp := path(b) + ".new"
			if err := os.WriteFile(tmp, []byte(off), 0o644); err != nil { // #nosec G306 -- the settings file's mode
				t.Fatal(err)
			}
			if err := os.Rename(tmp, path(b)); err != nil {
				t.Fatal(err)
			}
		},
		"removed": func(t *testing.T, b *readerBed) { _ = os.Remove(path(b)) },
		"a symlink to a file that says all": func(t *testing.T, b *readerBed) {
			real := path(b) + ".real"
			_ = os.Rename(path(b), real)
			if err := os.Symlink(real, path(b)); err != nil {
				t.Fatal(err)
			}
		},
		"a folder": func(t *testing.T, b *readerBed) {
			_ = os.Remove(path(b))
			if err := os.Mkdir(path(b), 0o755); err != nil { // #nosec G301 -- a test folder
				t.Fatal(err)
			}
		},
		"a FIFO": func(t *testing.T, b *readerBed) {
			_ = os.Remove(path(b))
			if err := syscall.Mkfifo(path(b), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a second hard link": func(t *testing.T, b *readerBed) {
			if err := os.Link(path(b), path(b)+".link"); err != nil {
				t.Fatal(err)
			}
		},
		"mode group-writable": func(t *testing.T, b *readerBed) {
			if err := os.Chmod(path(b), 0o664); err != nil { // #nosec G302 -- the test makes the file refusable
				t.Fatal(err)
			}
		},
	}
}

// checkSwitchOff makes one change and reads once.
func checkSwitchOff(t *testing.T, name string, change func(t *testing.T, b *readerBed)) {
	b := newReaderBed(t, verifyAll)
	b.override("[iperf]\nduration = 9\n")
	if s := b.r.Read(); s.Web.Actions != ActionsAll || s.Iperf.Duration != 9 {
		t.Fatalf("before: %+v", s.Web)
	}
	change(t, b)
	done := make(chan Settings, 1)
	go func() { done <- b.r.Read() }()
	var s Settings
	select {
	case s = <-done:
	case <-testDeadline(t):
		t.Fatal("the read hangs")
	}
	readsRefuseIt := name == "a second hard link" || name == "mode group-writable"
	if name == "truncated in the word" || readsRefuseIt {
		t.Logf("%s: state %s reason %q actions %q override %s", name, s.State, s.Reason, s.Web.Actions, s.Override.State)
	}
	if s.Web.Actions == ActionsAll || s.Override.State == OverrideApplied || s.Iperf.Duration == 9 {
		if readsRefuseIt {
			return // what Read itself takes is not the Reader's to change
		}
		t.Fatalf("after the change the page's settings still count: %+v %+v duration %d", s.Web, s.Override, s.Iperf.Duration)
	}
	if want := ReadMerged(b.src, b.ov); !reflect.DeepEqual(s, want) {
		t.Errorf("the reader's answer is not a fresh read's:\n%+v\n%+v", s, want)
	}
}

// testDeadline closes after the test binary's own patience for one read (no real clock is read:
// a goroutine that yields many times stands in for "long").
func testDeadline(t *testing.T) <-chan struct{} {
	t.Helper()
	ch := make(chan struct{})
	go func() {
		for range 20_000_000 {
			runtime.Gosched() // a yield point (the verifier had an empty critical section here)
		}
		close(ch)
	}()
	return ch
}

// The file changes between the hash and the parse, in ways the implementer's test does not try:
// to a switch-off, to nothing, to a file with a longer line than the hashed one had bytes, and
// back to the very bytes that were hashed. The answer is always a fresh read's of the file as
// it is after the change.
func TestVerifyR2ReaderChangeBetweenHashAndParse(t *testing.T) {
	off := strings.Replace(verifyAll, "actions = all", "actions = off", 1)
	for name, to := range map[string]string{
		"to a switch-off":  off,
		"to nothing":       "",
		"to a longer line": verifyAll + "[speedtest]\n# " + strings.Repeat("y", 4*len(verifyAll)) + "\niperf3_interval_min = 45\n",
		"removed":          "\x00remove",
	} {
		b := newReaderBed(t, verifyAll)
		b.override("[iperf]\nduration = 9\n")
		b.r.Read()
		writeConf(t, b.src.Folder, verifyAll+"# a first change, so that the next read parses\n", 0o644)
		b.r.between = func() {
			if to == "\x00remove" {
				_ = os.Remove(filepath.Join(b.src.Folder, FileName))
				return
			}
			writeConf(t, b.src.Folder, to, 0o644)
		}
		got := b.r.Read()
		b.r.between = nil
		want := ReadMerged(b.src, b.ov)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the reader gives\n%+v\na fresh read gives\n%+v", name, got, want)
		}
		if again := b.r.Read(); !reflect.DeepEqual(again, want) {
			t.Errorf("%s: the next read differs", name)
		}
	}
}

// The verifier's finding candidate, now a check: a caller that changed a slice of one answer
// changed every later answer. Every answer has its own slices now
// (TestReaderAnswersAreTheCallersOwn has the other shared parts).
func TestVerifyR2ReaderAnswersShareNoSlices(t *testing.T) {
	b := newReaderBed(t, verifyAll)
	s := b.r.Read()
	if len(s.Iperf.ExtraServers) != 1 {
		t.Fatalf("extra servers %v", s.Iperf.ExtraServers)
	}
	s.Iperf.ExtraServers[0] = "198.51.100.66:1"
	if got := b.r.Read().Iperf.ExtraServers[0]; got != "192.0.2.11:5201" {
		t.Errorf("a caller's write to one answer is in the next answer: extra server %q", got)
	}
}

// Many readers while root's file flips between all and off and the override between two values:
// every answer is one of the four whole states, never a mix, and after the last write the answer
// is the file's (run it with -race).
func TestVerifyR2ReaderManyReadersWhileTheFilesChange(t *testing.T) {
	off := strings.Replace(verifyAll, "actions = all", "actions = off", 1)
	dir := t.TempDir()
	src := Source{Folder: filepath.Join(dir, "nmb"), Owner: me()}
	if err := os.Mkdir(src.Folder, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	writeConf(t, src.Folder, verifyAll, 0o644)
	var mu sync.Mutex
	raw := []byte("[iperf]\nduration = 9\n")
	ov := Overlay{Limits: routerLimits(), Read: func() ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]byte(nil), raw...), nil
	}}
	r := NewReader(src, ov)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go readUntil(t, r, stop, &wg)
	}
	for i := range 300 {
		text := verifyAll
		if i%2 == 1 {
			text = off
		}
		tmp := filepath.Join(src.Folder, "tmp")
		if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil { // #nosec G306 -- the settings file's mode
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(src.Folder, FileName)); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		raw = []byte("[iperf]\nduration = " + map[bool]string{true: "9", false: "7"}[i%3 == 0] + "\n")
		mu.Unlock()
	}
	close(stop)
	wg.Wait()
	if s := r.Read(); s.Web.Actions != ActionsOff || s.Iperf.Duration != 5 {
		t.Errorf("after the last write (off): %+v duration %d", s.Web, s.Iperf.Duration)
	}
}

// wholeState fails the test when an answer is not one of the whole states of the two files.
func wholeState(t *testing.T, s Settings) {
	switch {
	case s.State != StateOK: // caught between the rename's two states: fail closed
		if s.Web.Actions == ActionsAll || s.Override.State == OverrideApplied {
			t.Errorf("not read and still open: %+v", s.Web)
		}
	case s.Web.Actions == ActionsAll && s.Override.State == OverrideApplied && (s.Iperf.Duration == 9 || s.Iperf.Duration == 7):
	case s.Web.Actions == ActionsOff && s.Override.State == OverrideOff && s.Iperf.Duration == 5:
	default:
		t.Errorf("a mixed answer: actions %q override %+v duration %d", s.Web.Actions, s.Override, s.Iperf.Duration)
	}
}

// readUntil reads until stop is closed; every answer must be a whole state.
func readUntil(t *testing.T, r *Reader, stop <-chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()
	for {
		select {
		case <-stop:
			return
		default:
		}
		wholeState(t, r.Read())
	}
}
