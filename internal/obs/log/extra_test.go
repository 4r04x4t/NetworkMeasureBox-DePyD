package log

import (
	"strconv"
	"strings"
	"testing"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
)

// T-C03-11 (REQ-PP-0153, REQ-TS-0088, REQ-CL-0255, KF-0140): components at debug writing far more
// than their files hold on a 16 MiB and a 48 MiB log RAM disk shared by 12 writers: every
// component's files stay within its budget and all of them within 40 % of the file system.
func TestFilesWithinShare(t *testing.T) {
	// One subtest per disk size: each bed's hang guard (newBed) then covers its own size only.
	for _, size := range []int64{16 << 20, 48 << 20} {
		t.Run(strconv.FormatInt(size>>20, 10)+"MiB", func(t *testing.T) {
			b := newBed(t, func(o *Options) { o.Settings.Level = "DEBUG" })
			var total int64
			for _, comp := range []Component{CompNetd(), CompProbe(), CompSpeed()} {
				total += fillWithinBudget(t, b, comp, size)
			}
			if share := size * SharePct / 100; total > share {
				t.Errorf("%d MiB: the log files hold %d bytes, more than 40 %% (%d)", size>>20, total, share)
			}
			b.core.Close()
		})
	}
}

// fillWithinBudget writes about 2.8 MB of debug lines for one of 12 writers and checks that its
// files stay within its budget; it returns their size.
func fillWithinBudget(t *testing.T, b *bed, comp Component, size int64) int64 {
	t.Helper()
	f := compFolders(t, comp.String())
	l := b.logger(comp, f.options(12, ramFS(uint64(size)))) // #nosec G115 -- a positive test size
	bud, _ := l.st.file.state()
	text := strings.Repeat("d", 900)
	for i := range 3000 {
		l.Debug("detail", text, Int("i", int64(i)))
		if i%200 == 0 {
			l.st.file.ask(fileCmd{}) // written up to here: no line dropped by the queue
		}
	}
	l.st.file.ask(fileCmd{})
	var sum int64
	for _, n := range fileNames(t, f.logPath) {
		sum += n
	}
	if limit := bud.FileBytes * int64(bud.Backups+1); sum > limit {
		t.Errorf("%d MiB: %s holds %d bytes, its budget %d", size>>20, comp, sum, limit)
	}
	return sum
}

// T-C03-09 (O-F04-321): the table of open windows is bounded: 600 keys with a repeat each push the
// oldest windows out, whose counts are flushed at once.
func TestRepeatTableBound(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{})
	for i := range 600 {
		l.Info("key_flood", "a key", Int("k", int64(i)))
		l.Info("key_flood", "a key", Int("k", int64(i)))
	}
	b.waitFor("the early flushes", func() bool {
		n := 0
		for _, m := range b.lines("key_flood") {
			if m["values"].(map[string]any)["repeated"] != nil {
				n++
			}
		}
		return n == 600-repeatKeys
	})
	b.core.repeat.mu.Lock()
	open := b.core.repeat.order.Len()
	b.core.repeat.mu.Unlock()
	if open > repeatKeys {
		t.Errorf("%d open windows", open)
	}
}

// The adapters of C-03a's notices (C-03a request 9): one line per change of a state file, with
// the repeat suppression; an IPC notice with codes and the uid only.
func TestNoticeAdapters(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{})
	for range 1000 {
		l.StateFileNotice(statefile.Notice{Event: statefile.EventAbsent, Level: statefile.LevelInfo, File: "STATE/netd/x.json",
			Reason: statefile.ReasonMissing})
	}
	if got := b.lines(statefile.EventAbsent); len(got) != 1 || got[0]["level"] != "info" ||
		got[0]["values"].(map[string]any)["reason"] != "missing" {
		t.Errorf("state file lines: %v", got)
	}
	l.IPCNotice(ipc.Notice{Event: "ipc_refused", UID: 1234, Verb: "log.purge", Code: ipc.CodeRefused})
	got := b.lines("ipc_refused")
	if len(got) != 1 || got[0]["level"] != "warn" || got[0]["values"].(map[string]any)["uid"] != 1234.0 ||
		got[0]["values"].(map[string]any)["code"] != "refused" {
		t.Errorf("ipc lines: %v", got)
	}
}
