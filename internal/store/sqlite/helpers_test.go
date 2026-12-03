package sqlite

import (
	"bytes"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
	fakeclock "nmb/internal/testbed/clock"
)

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

type bed struct {
	dir    string
	clk    *fakeclock.FakeClock
	synced atomic.Bool // what the store's own prune ticker is told
}

func newBed(t *testing.T) *bed {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &bed{dir: dir, clk: fakeclock.New(t0, nil)}
}

func (b *bed) opts() Options {
	return Options{Dir: b.dir, Profile: Profiles["standard"], Clock: b.clk,
		Version: store.Some("dev+0123456789ab"), Rand: bytes.NewReader(bytes.Repeat([]byte{0xab}, 16)), Synced: b.synced.Load}
}

func (b *bed) open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(b.opts())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// raw opens a second, plain connection for checks the store gives no call for.
func (b *bed) raw(t *testing.T) *sq.Conn {
	t.Helper()
	c, err := sq.OpenFlags(filepath.Join(b.dir, LiveName), sq.OPEN_READWRITE)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.BusyTimeout(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func queryInt(t *testing.T, c *sq.Conn, q string) int64 {
	t.Helper()
	n, err := pragmaInt(c, q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func queryText(t *testing.T, c *sq.Conn, q string) string {
	t.Helper()
	st, _, err := c.Prepare(q)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !st.Step() {
		t.Fatalf("%s: no row: %v", q, st.Err())
	}
	return st.ColumnText(0)
}

func mustErrCode(t *testing.T, err error, kind error, code string) {
	t.Helper()
	e, ok := err.(*store.Error)
	if !ok || e.Kind != kind || e.Code != code {
		t.Fatalf("error %v, want %v with code %q", err, kind, code)
	}
}

// mustRefusedKept opens the bed and checks the live file was refused with code, kept under
// live.db.refused.<UTC> with the bytes given, and that the store runs on a new file.
func mustRefusedKept(t *testing.T, b *bed, before []byte, code string) {
	t.Helper()
	s := b.open(t)
	h, err := s.Health(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Refused) != 1 || h.Refused[0].Reason != code || h.Refused[0].File != "live" {
		t.Fatalf("refused %+v, want one live %s", h.Refused, code)
	}
	got, err := os.ReadFile(filepath.Join(b.dir, h.Refused[0].Name)) // #nosec G304 -- the test's own folder
	if err != nil || !bytes.Equal(got, before) {
		t.Fatalf("refused file not kept byte-identical: %v", err)
	}
}
