package nmbdlink

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 30 * time.Second

var start = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// folderOf is the fake's run folder as the bot's profile would name nmbd's.
func folderOf(n *bottest.FakeNmbd) Folder {
	return Folder{Root: n.Root, RootRule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup},
		Name: n.Name, Rule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup, Mode: 0o750}}
}

func startNmbd(t *testing.T, clk *tclock.FakeClock, details map[string]any) *bottest.FakeNmbd {
	t.Helper()
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	n, err := bottest.StartNmbd(clk, run, details)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	return n
}

// Brief 5.3 point 1, D4: the record is asked for over the control socket and read; without a
// fresh record of nmbd's nothing is concluded.
func TestAskReadsTheRecord(t *testing.T) {
	clk := tclock.New(start, nil)
	n := startNmbd(t, clk, map[string]any{"pid": int64(77), "starts": int64(2), "line": "down", "clock_synced": true,
		"speed_state": "running", "outage_current": "2026-11-30T11:59:00Z all_targets_lost lost_timeout 9 lost_unsendable 0"})
	ctx := tier.RealDeadline(t, hangLimit)
	s, ok := Ask(ctx, clk, folderOf(n))
	if !ok || s.Pid != 77 || s.Starts != 2 || s.Line != "down" || !s.ClockSynced || !s.SpeedRunning || s.Current == nil ||
		s.Current.Cause != "all_targets_lost" || s.Last != nil || s.Speed != nil {
		t.Fatalf("snapshot %+v, %v", s, ok)
	}
	if err := n.Set(map[string]any{"pid": int64(77), "line": "up"}); err != nil {
		t.Fatal(err)
	}
	if s, ok := Ask(ctx, clk, folderOf(n)); !ok || s.Line != "up" || s.Current != nil {
		t.Fatalf("the next record: %+v, %v", s, ok)
	}
	if n.Calls() != 2 {
		t.Errorf("%d calls for two asks", n.Calls())
	}
	// a hung nmbd: its record is fresh for 15 s and then no record
	n.Freeze(true)
	clk.Advance(15 * time.Second)
	if _, ok := Ask(ctx, clk, folderOf(n)); !ok {
		t.Error("a record of exactly 15 s is refused")
	}
	clk.Advance(time.Second)
	if s, ok := Ask(ctx, clk, folderOf(n)); ok {
		t.Errorf("a stale record is read: %+v", s)
	}
	n.Freeze(false)
	if _, ok := Ask(ctx, clk, folderOf(n)); !ok {
		t.Error("a record confirmed again is refused")
	}
	// the folder is not what the profile says: another owner, another mode
	f := folderOf(n)
	f.Rule.UID++
	if _, ok := Ask(ctx, clk, f); ok {
		t.Error("a folder of another owner is used")
	}
	f = folderOf(n)
	f.Rule.Mode = 0o700
	if _, ok := Ask(ctx, clk, f); ok {
		t.Error("a folder of another mode is used")
	}
	f = folderOf(n)
	f.Name = "other"
	if _, ok := Ask(ctx, clk, f); ok {
		t.Error("a folder that is not there is used")
	}
	// another boot at the reader: no age across boots
	if _, ok := Ask(ctx, tclock.New(start, nil, tclock.WithBootUnknown()), folderOf(n)); ok {
		t.Error("a record is read without a boot stamp")
	}
	n.Stop()
	if s, ok := Ask(context.Background(), clk, folderOf(n)); ok {
		t.Errorf("a record without a server: %+v", s)
	}
}

// The boot source reads the kernel's two files and gives nothing for a file that is not of
// its form.
func TestBootFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	b := BootFiles{IDPath: write("id", id+"\n"), UptimePath: write("up", "12345.67 9876.54\n")}
	if got, ok := b.BootID(); !ok || got != id {
		t.Errorf("boot id %q %v", got, ok)
	}
	if got, ok := b.Boottime(); !ok || got != 12345*time.Second+670*time.Millisecond {
		t.Errorf("boottime %v %v", got, ok)
	}
	for _, text := range []string{"", id, "0F8FAD5B-D9CB-469F-A165-70867728950E\n", id[:35] + "g\n", id + "\n\n", "0f8fad5bd9cb-469f-a165-70867728950e0\n"} {
		if got, ok := (BootFiles{IDPath: write("bad", text)}).BootID(); ok && text != id {
			t.Errorf("boot id %q taken as %q", text, got)
		}
	}
	for _, text := range []string{"", "12345.67", "12345.6 1.00\n", "12345 1.00\n", ".67 1.00\n", "-1.00 1.00\n", "1e3.00 1.00\n", "99999999999.00 1.00\n", "12.3x 1.00\n"} {
		if got, ok := (BootFiles{UptimePath: write("bad", text)}).Boottime(); ok {
			t.Errorf("uptime %q taken as %v", text, got)
		}
	}
	if _, ok := (BootFiles{IDPath: filepath.Join(dir, "none")}).BootID(); ok {
		t.Error("a missing file gives a boot id")
	}
	if _, ok := (BootFiles{UptimePath: write("long", string(make([]byte, 200)))}).Boottime(); ok {
		t.Error("a file over the bound gives an uptime")
	}
	if NewBootSource() == nil {
		t.Error("no boot source")
	}
}
