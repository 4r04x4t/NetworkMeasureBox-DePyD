package log

import (
	"strconv"
	"sync"
	"time"

	"nmb/internal/statefile"
)

// LogFS is what the platform knows about the LOG root (F-04d 4.9.2 Statvfs, Mounts; the bridge
// state for the mixed share), asked at start, at each rotation and every 15 minutes.
type LogFS struct {
	Size        FsSize
	RAM         bool // tmpfs or ramfs
	RAMKnown    bool
	PythonUnits int  // Python units the bridge state lists
	SharedFS    bool // LOG and Python's /var/log/nmb are on one file system
}

// fsRecheck is how often the file sink asks for the size again (brief 3.5.3).
const fsRecheck = 15 * time.Minute

// maxBackupName is the highest rotated copy a component may have (F-04a backup_count ≤ 10):
// copies above the budget's count are this component's own files and are removed.
const maxBackupName = 10

// fileCmd is a request to the file sink's goroutine, which alone touches the files.
type fileCmd struct {
	purge string // a log.purge scope, or "" for a re-check of the budget
	reply chan []Cleared
}

type fileItem struct {
	line     []byte
	internal bool
}

// fileSink writes LOG/<comp>/<comp>.jsonl from its own goroutine (brief 3.5.2): one writer,
// enforced by the lock on the folder descriptor, which rotation and purge never rename or remove.
type fileSink struct {
	st    *compState
	dir   Folder
	rule  statefile.FileRule
	name  string
	fs    func() LogFS
	conf  fileConf
	lines chan fileItem
	cmds  chan fileCmd
	quit  chan struct{}
	done  chan struct{}

	mu     sync.Mutex // guards the facts below for the status
	budget BudgetResult
	share  int

	cur   AppendFile
	sizes [maxBackupName + 1]int64 // the active file and each copy, as this writer knows them
}

// fileConf is what [logging] says about the file.
type fileConf struct {
	enabled  bool
	maxBytes int64
	backups  int
	writers  int
}

// openFileSink takes the folder's lock and starts the writer. A second writer of the same
// component's file fails here with an error that names the folder (KF-0254).
func openFileSink(st *compState, dir Folder, rule statefile.FileRule, fs func() LogFS, conf fileConf) (*fileSink, error) {
	if err := dir.TryLock(); err != nil {
		return nil, err
	}
	f := &fileSink{st: st, dir: dir, rule: rule, name: st.comp.code + ".jsonl", fs: fs, conf: conf,
		lines: make(chan fileItem, sinkQueue), cmds: make(chan fileCmd), quit: make(chan struct{}),
		done: make(chan struct{})}
	f.sizes[0] = fileSize(dir, f.name, f.ruleFor(1<<62))
	for i := 1; i <= maxBackupName; i++ {
		f.sizes[i] = fileSize(dir, f.copyName(i), f.ruleFor(1<<62))
	}
	f.recheck()
	go f.run()
	return f, nil
}

func (f *fileSink) copyName(i int) string { return f.name + "." + strconv.Itoa(i) }

// fileSize is the size of an existing file of this writer, or 0 when it is absent. statefile's
// Entry has no size yet (request R3), so the file is opened for append, measured and closed: an
// open of an absent name would create it, so the name is checked first.
func fileSize(dir Folder, name string, r statefile.FileRule) int64 {
	if _, err := dir.Lstat(name); err != nil {
		return 0
	}
	a, err := dir.OpenAppend(name, r)
	if err != nil {
		return 0
	}
	defer func() { _ = a.Close() }()
	return a.Size()
}

func (f *fileSink) ruleFor(maxBytes int64) statefile.FileRule {
	r := f.rule
	r.MaxBytes = maxBytes
	return r
}

func (f *fileSink) offer(line []byte, internal bool) {
	select {
	case f.lines <- fileItem{line: line, internal: internal}:
	default:
		f.st.core.count.dropped[sinkFile].Add(1)
	}
}

func (f *fileSink) run() {
	defer close(f.done)
	tick := f.st.core.clk.NewTicker(fsRecheck)
	defer tick.Stop()
	for {
		select {
		case it := <-f.lines:
			f.write(it)
		case <-f.quit:
			f.drain()
			return
		case cmd := <-f.cmds:
			cmd.reply <- f.handle(cmd)
		case <-tick.C():
			f.recheck()
		}
	}
}

// handle runs a request after the lines queued before it were written, so a purge clears what
// was logged up to the request and a re-check sees the file as it is.
func (f *fileSink) handle(cmd fileCmd) []Cleared {
	for len(f.lines) > 0 {
		f.write(<-f.lines)
	}
	if cmd.purge == "" {
		f.recheck()
		return nil
	}
	return f.purge(cmd.purge)
}

// recheck asks the file system again and recomputes the budget (start, each rotation, every 15
// minutes, a change of [logging]); it turns the sink off and on.
func (f *fileSink) recheck() {
	facts := f.fs()
	share := MixedShare(facts.PythonUnits, facts.SharedFS)
	f.mu.Lock()
	conf := f.conf
	f.mu.Unlock()
	var b BudgetResult
	switch {
	case !conf.enabled:
		b = BudgetResult{OffReason: OffDisabled}
	case !facts.RAMKnown || !facts.Size.Known:
		b = BudgetResult{OffReason: OffFsUnknown}
	case !facts.RAM:
		b = BudgetResult{OffReason: OffPersistentFS}
	default:
		b = Budget(facts.Size, conf.writers, conf.maxBytes, conf.backups, share)
	}
	f.mu.Lock()
	was := f.budget
	f.budget, f.share = b, share
	f.mu.Unlock()
	if !b.Enabled {
		f.closeFile()
	}
	if b.OffReason != was.OffReason && !b.Enabled && b.OffReason != OffDisabled {
		f.st.logger().Warn("log_file_off", "the log file is off",
			Code("reason", b.OffReason), Str("folder", f.dir.Label()))
	}
}

func (f *fileSink) state() (BudgetResult, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.budget, f.share
}

func (f *fileSink) write(it fileItem) {
	b, _ := f.state()
	if !b.Enabled {
		return
	}
	n := int64(len(it.line))
	if f.cur != nil && f.sizes[0]+n > b.FileBytes {
		f.rotate(b)
		if b, _ = f.state(); !b.Enabled {
			return
		}
	}
	if f.cur == nil && !f.open(b, it.internal) {
		return
	}
	if err := f.cur.WriteLines(it.line); err != nil {
		f.st.core.sinkFailed(sinkFile, f.st, err, it.internal)
		f.closeFile() // reopened with fstat's size at the next line
		return
	}
	f.sizes[0] += n
}

func (f *fileSink) open(b BudgetResult, internal bool) bool {
	a, err := f.dir.OpenAppend(f.name, f.ruleFor(b.FileBytes))
	if err != nil {
		f.st.core.sinkFailed(sinkFile, f.st, err, internal)
		return false
	}
	f.cur, f.sizes[0] = a, a.Size()
	return true
}

func (f *fileSink) closeFile() {
	if f.cur != nil {
		_ = f.cur.Close()
		f.cur = nil
	}
}

// rotate renames .k-1 to .k down to the active file to .1 and starts a new file; copies above the
// budget's count are removed. Copies are never compressed.
func (f *fileSink) rotate(b BudgetResult) {
	f.closeFile()
	f.st.core.count.rotations.Add(1)
	for i := maxBackupName; i > b.Backups; i-- {
		f.removeCopy(i)
	}
	for i := b.Backups; i >= 1; i-- {
		from := f.name
		if i > 1 {
			from = f.copyName(i - 1)
		}
		f.move(from, i)
	}
	if b.Backups == 0 {
		f.removeActive()
	}
	f.recheck()
}

// move renames a file over copy i; a file the move cannot take (larger than the limit after a
// change of the budget) is removed instead.
func (f *fileSink) move(from string, i int) {
	src := 0
	if from != f.name {
		src = i - 1
	}
	if f.sizes[src] == 0 {
		if _, err := f.dir.Lstat(from); err != nil {
			return
		}
	}
	if err := f.dir.Rename(from, f.copyName(i), f.ruleFor(max(f.sizes[src], 1))); err != nil {
		_ = f.dir.Remove(from)
		f.sizes[src] = 0
		return
	}
	f.sizes[i], f.sizes[src] = f.sizes[src], 0
}

func (f *fileSink) removeCopy(i int) int64 {
	n := f.sizes[i]
	if err := f.dir.Remove(f.copyName(i)); err != nil {
		return 0
	}
	f.sizes[i] = 0
	return n
}

// removeActive empties the active file by its own writer: removed and created again with the
// next line (statefile's Appender has no truncate yet, request R2), so nothing is cut under
// another writer.
func (f *fileSink) removeActive() int64 {
	f.closeFile()
	n := f.sizes[0]
	if err := f.dir.Remove(f.name); err != nil {
		return 0
	}
	f.sizes[0] = 0
	return n
}

// ask runs a request on the writer's goroutine.
func (f *fileSink) ask(cmd fileCmd) []Cleared {
	cmd.reply = make(chan []Cleared, 1)
	select {
	case f.cmds <- cmd:
		return <-cmd.reply
	case <-f.done:
		return nil
	}
}

// reconfigure applies a change of [logging] (B11: live).
func (f *fileSink) reconfigure(conf fileConf) {
	f.mu.Lock()
	f.conf = conf
	f.mu.Unlock()
	f.ask(fileCmd{})
}

// drain writes the queued lines at a stop and closes the file.
func (f *fileSink) drain() {
	for {
		select {
		case it := <-f.lines:
			f.write(it)
		default:
			f.closeFile()
			return
		}
	}
}

// close stops the writer after the queued lines; the folder's lock goes with the folder. The
// channel stays open, so a later line is queued or dropped, never a panic.
func (f *fileSink) close() {
	select {
	case <-f.quit:
	default:
		close(f.quit)
	}
	<-f.done
}
