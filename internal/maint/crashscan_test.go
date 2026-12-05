//go:build !router

package maint

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

type fakeCrash struct {
	logs    map[string]string
	written map[string][]byte
	asked   []string
}

func (f *fakeCrash) UnitLog(u string) ([]byte, error) {
	f.asked = append(f.asked, u)
	l, ok := f.logs[u]
	if !ok {
		return nil, errors.New("no journal")
	}
	return []byte(l), nil
}

func (f *fakeCrash) WriteCrash(u string, b []byte) error {
	f.written[u] = b
	return nil
}

const netdPanic = `starting
nmb-netd.service: Main process exited, code=exited, status=0/SUCCESS
level=info event=start
panic: runtime error: index out of range [3] with length 3

goroutine 7 [running]:
nmb/internal/netd.(*X).y(token=hunter2secretvalue0123456789abcdef)
nmb-netd.service: Main process exited, code=exited, status=2/INVALIDARGUMENT
nmb-netd.service: Failed with result 'exit-code'.`

// LEFTOVERS-1 item 1: the trace from its panic line to systemd's exit line is handed over,
// masked; the units read are only the fixed list.
func TestCrashScanHandsOverTheMaskedTrace(t *testing.T) {
	f := &fakeCrash{logs: map[string]string{"nmb-netd.service": netdPanic}, written: map[string][]byte{}}
	c := &CrashScanner{Sys: f, Scrub: func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("hunter2"), []byte("***")) }}
	c.Run()
	got := string(f.written["nmb-netd.service"])
	if !strings.HasPrefix(got, "panic: runtime error") || !strings.Contains(got, "goroutine 7") || strings.Contains(got, "event=start") {
		t.Fatalf("trace %q", got)
	}
	if strings.Contains(got, "hunter2") || strings.Contains(got, "Main process") {
		t.Fatalf("not masked or systemd's line kept: %q", got)
	}
	if !slices.Equal(f.asked, CrashUnits()) || !slices.Equal(c.Found, []string{"nmb-netd.service"}) {
		t.Fatalf("asked %v found %v", f.asked, c.Found)
	}
}

// A clean exit, another code, another unit's line or no scrubber hands nothing over.
func TestCrashScanRefusals(t *testing.T) {
	for name, log := range map[string]string{
		"clean":      "x\nnmb-netd.service: Main process exited, code=exited, status=0/SUCCESS",
		"usage":      "panic: no\nnmb-netd.service: Main process exited, code=exited, status=1/FAILURE",
		"other unit": "panic: no\nnmb-bot.service: Main process exited, code=exited, status=70/n/a",
		"signal":     "panic: no\nnmb-netd.service: Main process exited, code=killed, status=9/KILL",
	} {
		if got := LastCrash([]byte(log), "nmb-netd.service"); got != nil {
			t.Errorf("%s: %q", name, got)
		}
	}
	f := &fakeCrash{logs: map[string]string{"nmb-netd.service": netdPanic}, written: map[string][]byte{}}
	(&CrashScanner{Sys: f}).Run()
	if len(f.written) != 0 || len(f.asked) != 0 {
		t.Fatalf("without a scrubber: %v", f.written)
	}
	if _, err := (Machine{}).UnitLog("sshd.service"); err == nil {
		t.Fatal("a unit outside the list was read")
	}
	if err := (Machine{}).WriteCrash("../x", nil); err == nil {
		t.Fatal("a unit outside the list was written")
	}
}

// Exit 70 without a trace line keeps the unit's last lines; a long trace is cut at a line end.
func TestCrashScanTailAndBound(t *testing.T) {
	var b strings.Builder
	for range 100 {
		b.WriteString("level=err event=bot_panic\n")
	}
	b.WriteString("nmb-bot.service: Main process exited, code=exited, status=70/n/a\n")
	got := LastCrash([]byte(b.String()), "nmb-bot.service")
	if n := strings.Count(string(got), "\n") + 1; n != crashTailLines {
		t.Fatalf("%d lines", n)
	}
	long := "panic: x\n" + strings.Repeat(strings.Repeat("a", 99)+"\n", 400) + "nmb-bot.service: Main process exited, code=exited, status=70/n/a"
	got = LastCrash([]byte(long), "nmb-bot.service")
	if len(got) > CrashTraceMax || !strings.HasPrefix(string(got), "panic: x") || got[len(got)-1] != 'a' {
		t.Fatalf("%d bytes", len(got))
	}
	if CrashImportName("nmb-bot.service") != "crash-nmb-bot.trace" {
		t.Fatal(CrashImportName("nmb-bot.service"))
	}
}

func FuzzLastCrash(f *testing.F) {
	f.Add([]byte(netdPanic))
	f.Fuzz(func(t *testing.T, b []byte) {
		if got := LastCrash(b, "nmb-netd.service"); len(got) > CrashTraceMax {
			t.Fatal(len(got))
		}
	})
}

// GAPS-LAST: a scan that cannot take the lock reads no journal (the other scan holds the
// cursors); with the lock it reads and gives the lock back.
func TestCrashScanLock(t *testing.T) {
	f := &fakeCrash{logs: map[string]string{"nmb-netd.service": netdPanic}, written: map[string][]byte{}}
	c := &CrashScanner{Sys: f, Scrub: func(b []byte) []byte { return b }, Lock: func() (func(), error) { return nil, errors.New("busy") }}
	c.Run()
	if len(f.asked) != 0 || len(f.written) != 0 {
		t.Fatalf("read without the lock: %v", f.asked)
	}
	held := false
	c.Lock = func() (func(), error) { held = true; return func() { held = false }, nil }
	c.Run()
	if len(f.written) != 1 || held {
		t.Fatalf("written %d, lock held after the run %v", len(f.written), held)
	}
}
