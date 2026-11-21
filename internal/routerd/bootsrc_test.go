package routerd

import (
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/host"
)

// fixtureFiles writes the two kernel files of the boot source as fixtures of the test's own
// folder; "" leaves a file out.
func fixtureFiles(t *testing.T, id, uptime string) bootFiles {
	t.Helper()
	dir, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	b := bootFiles{idPath: filepath.Join(dir, "boot_id"), uptimePath: filepath.Join(dir, "uptime")}
	if id != "" {
		writeFile(t, b.idPath, id, 0o444)
	}
	if uptime != "" {
		writeFile(t, b.uptimePath, uptime, 0o444)
	}
	return b
}

// B-R20: the boot id is the kernel's UUID as it stands in the file, and the boot time the
// first field of the uptime file; a clock built on the source gives the 8-digit boot stamp
// and the milliseconds.
func TestBootSourceReadsItsFiles(t *testing.T) {
	id := reservedBootID(3)
	src := fixtureFiles(t, id+"\n", "12345.67 54321.00\n")
	if got, ok := src.BootID(); !ok || got != id {
		t.Fatalf("BootID %q, %v; want %q", got, ok, id)
	}
	if got, ok := src.Boottime(); !ok || got != 12345*time.Second+670*time.Millisecond {
		t.Fatalf("Boottime %v, %v", got, ok)
	}
	stamp, ok := clock.New(src, nil).Boot()
	if !ok || stamp.Boot != id[:8] || stamp.Ms != 12345670 {
		t.Fatalf("clock on the source: %+v, %v", stamp, ok)
	}
}

// B-R20: unknown stays unknown. A boot id file that is missing, empty, too long or not a
// lower-case UUID gives no id, never a zero one, and a clock on it knows no boot. Planted: a
// zero stamp when the file is missing.
func TestBootIDUnknownStaysUnknown(t *testing.T) {
	good := reservedBootID(1)
	bad := map[string]string{
		"missing":           "",
		"only a line feed":  "\n",
		"zeros, no dashes":  strings.Repeat("0", 32) + "\n",
		"upper case":        "ABCDEF01" + good[8:] + "\n",
		"a digit short":     good[:35] + "\n",
		"a digit long":      good + "0\n",
		"a dash moved":      good[:7] + "-" + good[7:8] + good[9:] + "\n",
		"not hex":           "g" + good[1:] + "\n",
		"two lines":         good + "\n" + good + "\n",
		"spaces":            " " + good + "\n",
		"longer than bound": strings.Repeat("a", 4096),
	}
	for name, text := range bad {
		src := fixtureFiles(t, text, "100.00 1.00\n")
		if id, ok := src.BootID(); ok || id != "" {
			t.Errorf("boot id %s: %q, %v; want unknown", name, id, ok)
		}
		if stamp, ok := clock.New(src, nil).Boot(); ok || stamp != (clock.BootStamp{}) {
			t.Errorf("boot id %s: the clock gives the stamp %+v", name, stamp)
		}
	}
}

// B-R20: the same for the uptime file: missing or not of its form is unknown, never a zero
// time since boot; a clock on it gives no stamp. The first moment of a boot is a real reading.
func TestUptimeUnknownStaysUnknown(t *testing.T) {
	good := reservedBootID(1)
	bad := map[string]string{
		"missing":          "",
		"words":            "up for ages\n",
		"no decimals":      "12345 1.00\n",
		"one decimal":      "12345.6 1.00\n",
		"three decimals":   "12345.678 1.00\n",
		"no seconds":       ".67 1.00\n",
		"negative":         "-5.00 1.00\n",
		"no second field":  "12345.67\n",
		"too large":        "99999999999999999999.00 1.00\n",
		"over the maximum": "9000000001.00 1.00\n",
		"letters inside":   "12a45.67 1.00\n",
	}
	for name, text := range bad {
		src := fixtureFiles(t, good+"\n", text)
		if d, ok := src.Boottime(); ok || d != 0 {
			t.Errorf("uptime %s: %v, %v; want unknown", name, d, ok)
		}
		if stamp, ok := clock.New(src, nil).Boot(); ok || stamp != (clock.BootStamp{}) {
			t.Errorf("uptime %s: the clock gives the stamp %+v", name, stamp)
		}
	}
	if d, ok := fixtureFiles(t, good+"\n", "0.00 0.00\n").Boottime(); !ok || d != 0 {
		t.Errorf("uptime 0.00: %v, %v; want 0 and known", d, ok)
	}
	if d, ok := parseUptime("9000000000.99 1.00\n"); !ok || d != 9000000000*time.Second+990*time.Millisecond {
		t.Errorf("the largest uptime: %v, %v", d, ok)
	}
}

// The machine's boot source opens nothing until it is asked (cmd/nmbd makes it before the
// proof is checked; the files are read behind it), and names the two files.
func TestNewBootSourceIsLazy(t *testing.T) {
	src, ok := NewBootSource().(bootFiles)
	if !ok || src.idPath != bootIDPath || src.uptimePath != uptimePath || src.idPath == src.uptimePath {
		t.Fatalf("NewBootSource: %+v", src)
	}
}

// A file that fails while it is read is unknown, and so is one longer than its bound.
type failingReader struct {
	chunks []string
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, r.err
	}
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

func TestReadBounded(t *testing.T) {
	if got, ok := readBounded(&failingReader{chunks: []string{"ab", "cd"}}, 8); !ok || got != "abcd" {
		t.Errorf("two chunks: %q, %v", got, ok)
	}
	if got, ok := readBounded(&failingReader{chunks: []string{"abcd", "efgh", "i"}}, 8); ok || got != "" {
		t.Errorf("nine bytes with a bound of eight: %q, %v", got, ok)
	}
	if got, ok := readBounded(&failingReader{err: errors.New("gone")}, 8); ok || got != "" {
		t.Errorf("a reader that fails at once: %q, %v", got, ok)
	}
}

// Brief 3.7, 4: the clock-sync state is read with adjtimex in read mode (no mode bit), and the
// clock counts as synchronised only when the kernel says so both ways. A call that fails is
// "not known", never "synchronised".
func TestClockSynced(t *testing.T) {
	cases := []struct {
		name               string
		state              int
		status             int32
		err                error
		wantSynced, wantOK bool
	}{
		{"synchronised", 0, 0, nil, true, true},
		{"synchronised, a leap second pending", 1, 0x0010, nil, true, true},
		{"TIME_ERROR", 5, 0, nil, false, true},
		{"STA_UNSYNC", 0, 0x0040, nil, false, true},
		{"both", 5, 0x0040, nil, false, true},
		{"the call is refused", 0, 0, syscall.EPERM, false, false},
		{"the call is missing", 0, 0, syscall.ENOSYS, false, false},
	}
	for _, c := range cases {
		calls := 0
		synced, ok := clockSynced(func(tx *syscall.Timex) (int, error) {
			calls++
			if tx.Modes != 0 {
				t.Errorf("%s: adjtimex called with modes %#x: it must change nothing", c.name, tx.Modes)
			}
			tx.Status = c.status
			return c.state, c.err
		})
		if synced != c.wantSynced || ok != c.wantOK || calls != 1 {
			t.Errorf("%s: synced %v, known %v, %d calls; want %v, %v, 1", c.name, synced, ok, calls, c.wantSynced, c.wantOK)
		}
	}
}
