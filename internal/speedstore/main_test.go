package speedstore

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

// folder makes a 0750 folder of the test user and opens it as a checked root.
func folder(t *testing.T, name string) (*statefile.Dir, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(p, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o750); err != nil { // #nosec G302 -- the run folder's mode
		t.Fatal(err)
	}
	d, err := statefile.OpenRoot("RUN", p, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, p
}

func fileRule() statefile.FileRule {
	return statefile.FileRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o640, MaxBytes: 1}
}

// at is a fixed synced time: 2026-11-23 10:00 UTC.
func at() time.Time { return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC) }

func fakeClock(t time.Time) *tclock.FakeClock { return tclock.New(t, time.UTC) }

// stick is a fake stick: a folder and a switch for "mounted".
type stick struct {
	path    string
	mounted bool
	opens   int
}

func (s *stick) open() (*statefile.Dir, error) {
	s.opens++
	if !s.mounted {
		return nil, ErrNotMounted
	}
	return statefile.OpenRoot("DATA", s.path, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
}

func newStick(t *testing.T, mounted bool) *stick {
	t.Helper()
	_, p := folder(t, "nmb")
	return &stick{path: p, mounted: mounted}
}

func openStore(t *testing.T, run *statefile.Dir, st *stick, clk *tclock.FakeClock) *Store {
	t.Helper()
	o := Options{Clock: clk, Run: run, RunRule: fileRule(), StickRule: fileRule()}
	if st != nil {
		o.Stick = st.open
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func i64(v int64) *int64     { return &v }
func str(v string) *string   { return &v }
func f64(v float64) *float64 { return &v }

// okRow is a measured iperf3 row at ts.
func okRow(ts int64) Row {
	return Row{TS: ts, Trigger: "schedule", Status: "ok", Engine: "iperf3", DownBps: i64(94_000_000), UpBps: i64(38_000_000),
		ServerIP: str("192.0.2.10"), BoundIface: str("eth0.2"), Retransmits: i64(3), BytesDown: i64(117_500_000),
		StreamsDown: i64(4), IPVersion: i64(4), DurationMs: i64(10_012)}
}

func allRows(t *testing.T, s *Store) []Row {
	t.Helper()
	var out []Row
	after := int64(0)
	for {
		p, err := s.Rows(after, MaxPageRows)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Rows...)
		if !p.More {
			return out
		}
		after = p.Rows[len(p.Rows)-1].ID
	}
}

func dirRule() statefile.DirRule {
	return statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
}

func sysOps() statefile.Ops { return statefile.SystemOps() }

func fileRule2() statefile.FileRule {
	r := fileRule()
	r.MaxBytes = usageMaxBytes
	return r
}

// openMounted opens the stick's folder whatever the switch says (the test's own look).
func (s *stick) openMounted(t *testing.T) (*statefile.Dir, error) {
	t.Helper()
	d, err := statefile.OpenRoot("DATA", s.path, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	return d, nil
}

// otherDevice reports every second folder's fstat (the stick folder, after its parent) on
// another device.
type otherDevice struct {
	statefile.Ops
	n int
}

func (o *otherDevice) Fstat(fd int, st *syscall.Stat_t) error {
	err := o.Ops.Fstat(fd, st)
	o.n++
	if o.n == 2 {
		st.Dev++
	}
	return err
}
