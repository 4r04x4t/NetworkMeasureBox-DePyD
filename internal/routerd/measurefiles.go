package routerd

import (
	"net/netip"
	"strconv"
	"sync"
	"time"

	"nmb/internal/probe/minute"
	"nmb/internal/statefile"
)

// The recorder of the probe's minute summaries (package M-01, router addendum). Format 1 of
// internal/probe/minute (docs/cli/nmbd.md, "Probe minute files"):
//
//   - RUN/nmbd/probe.txt, always: the header and the most recent minutes, rewritten atomically
//     after every finished minute and never above ramFileMax bytes (the run root is a 64 KiB
//     tmpfs; this file and its temporary copy take two of its 32 names and at most 8 KiB);
//   - on the USB data stick when it is mounted (DataPlace, /mnt/nmb-data/nmb on the router):
//     every minute, appended to one file per UTC hour, pm-YYYYMMDDTHH.txt, each starting with
//     the header; a file never grows past DataPlace.File.MaxBytes (the init script's fsize limit
//     is 16 KiB per file), the rest of that hour goes to pm-YYYYMMDDTHH-2.txt and so on.
//
// A write that fails is counted and shown in the status; the minutes stay in RAM and the next
// minute writes again. Nothing here blocks the daemon's loop.

const (
	ramFileName = "probe.txt"
	ramFileMax  = 4 << 10
	// ramFileMode: read by the owner and its group, as the markers.
	ramFileMode = 0o640
	dataLabel   = "DATA"
	// maxParts bounds the files of one hour on the stick.
	maxParts       = 9
	minutesPerHour = 60
)

// storeState is where the minutes go (a code of the status record).
type storeState string

const (
	storeNone storeState = ""
	storeRAM  storeState = "ram"
	storeUSB  storeState = "usb"
)

// recorder keeps the recent lines and writes the files. Its fields are its goroutine's, except
// view, which the loop reads.
type recorder struct {
	dir     *statefile.Dir
	ramRule statefile.FileRule
	data    DataPlace
	addrs   []netip.Addr
	lines   [][]byte // the recent lines, oldest first
	size    int      // their bytes
	hour    int64    // the UTC hour of the stick's current file, and its part
	part    int
	mu      sync.Mutex
	view    recView
	// seal is the stop's seal (stopseal.go); nil: never sealed.
	seal *stopSeal
}

// recView is what the status shows of the recorder.
type recView struct {
	store                 storeState
	written               uint64 // minutes recorded
	ramErrors, dataErrors uint64
}

func newRecorder(dir *statefile.Dir, markers statefile.FileRule, data DataPlace, addrs []netip.Addr) *recorder {
	rule := markers
	rule.Mode, rule.MaxBytes = ramFileMode, ramFileMax
	return &recorder{dir: dir, ramRule: rule, data: data, addrs: addrs}
}

// run takes the finished minutes until the channel is closed; each batch (what is in the
// channel at once: the engine finishes the targets of a minute together) is written once.
// Between them it does the outage engine's writes (package M-02a; jobs nil: none), and the
// ones still waiting when the minutes end.
func (r *recorder) run(in <-chan minute.Summary, jobs <-chan outageJob, ow *outageWatch) {
	var batch []minute.Summary
	for {
		select {
		case s, ok := <-in:
			if !ok {
				ow.writeWaiting(jobs)
				return
			}
			batch = r.drain(in, append(batch[:0], s))
			r.write(batch)
		case j := <-jobs:
			ow.write(j)
		}
	}
}

// drain adds every summary already waiting in the channel to batch.
func (r *recorder) drain(in <-chan minute.Summary, batch []minute.Summary) []minute.Summary {
	for {
		select {
		case s, ok := <-in:
			if !ok {
				return batch
			}
			batch = append(batch, s)
		default:
			return batch
		}
	}
}

// line is the line of s, also kept among the recent lines; nil for a target the recorder does
// not know.
func (r *recorder) line(s minute.Summary) []byte {
	if s.Target < 0 || s.Target >= len(r.addrs) {
		return nil
	}
	l := minute.AppendLine(nil, s, r.addrs[s.Target])
	r.lines = append(r.lines, l)
	r.size += len(l)
	for len(r.lines) > 0 && r.size+len(minute.Header)+1 > ramFileMax {
		r.size -= len(r.lines[0])
		r.lines = r.lines[1:]
	}
	r.mu.Lock()
	r.view.written++
	r.mu.Unlock()
	return l
}

// write writes the RAM file once for the batch and appends its lines to the stick, each run of
// lines of one UTC hour to that hour's file (a batch may hold the last minute of one hour and
// the first of the next).
func (r *recorder) write(batch []minute.Summary) {
	if r.seal.sealed() {
		return // the stop has returned or is about to: nothing is written any more (KF-0509)
	}
	var lines []byte
	hour, store, dataErr := int64(-1), storeNone, false
	flush := func() {
		if len(lines) > 0 {
			st, failed := r.append(lines, hour)
			store, dataErr = st, dataErr || failed
		}
		lines = lines[:0]
	}
	for _, s := range batch {
		l := r.line(s)
		if l == nil {
			continue
		}
		if h := s.Minute / minutesPerHour; h != hour {
			flush()
			hour = h
		}
		lines = append(lines, l...)
	}
	flush()
	if hour < 0 || r.seal.sealed() {
		return
	}
	ramErr := r.writeRAM()
	r.mu.Lock()
	defer r.mu.Unlock()
	if ramErr != nil {
		r.view.ramErrors++
	}
	if dataErr {
		r.view.dataErrors++
	}
	r.view.store = store
}

// writeRAM replaces the RAM file with the header and the recent lines.
func (r *recorder) writeRAM() error {
	data := make([]byte, 0, r.size+len(minute.Header)+1)
	data = append(append(data, minute.Header...), '\n')
	for _, l := range r.lines {
		data = append(data, l...)
	}
	return r.dir.WriteAtomic(ramFileName, data, r.ramRule)
}

// append writes batch to the stick's file of the hour (hours since 1970, UTC); storeRAM when
// no stick is mounted, and true when one is and the write failed.
func (r *recorder) append(batch []byte, hour int64) (storeState, bool) {
	if r.data.Path == "" {
		return storeRAM, false
	}
	ops := r.data.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	root, err := statefile.OpenRootWith(ops, dataLabel, r.data.Path, r.data.Rule)
	if err != nil {
		return storeRAM, statefile.ReasonOf(err) != statefile.ReasonMissing
	}
	defer func() { _ = root.Close() }()
	if r.seal.sealed() {
		return storeRAM, false // sealed while the look at the stick waited
	}
	if hour != r.hour {
		r.hour, r.part = hour, 1
	}
	for ; r.part <= maxParts; r.part++ {
		switch appendLines(root, partName(hour, r.part), minute.Header, r.data.File, batch) {
		case appendDone:
			return storeUSB, false
		case appendFailed:
			return storeUSB, true
		}
	}
	return storeUSB, true
}

type appendResult uint8

const (
	appendDone appendResult = iota
	appendFull
	appendFailed
)

// appendLines writes batch to one file, the header first when the file is new.
func appendLines(root *statefile.Dir, name, header string, rule statefile.FileRule, batch []byte) appendResult {
	a, err := root.OpenAppend(name, rule)
	if err != nil {
		if statefile.ReasonOf(err) == statefile.ReasonOversized {
			return appendFull
		}
		return appendFailed
	}
	defer func() { _ = a.Close() }()
	out := batch
	if a.Size() == 0 {
		out = append(append([]byte(header), '\n'), batch...)
	}
	if err := a.WriteLines(out); err != nil {
		if statefile.ReasonOf(err) == statefile.ReasonOversized {
			return appendFull
		}
		return appendFailed
	}
	if a.Sync() != nil {
		return appendFailed
	}
	return appendDone
}

// partName is pm-YYYYMMDDTHH.txt for part 1 and pm-YYYYMMDDTHH-<n>.txt after it.
func partName(hour int64, part int) string {
	return partFile("pm-"+time.Unix(hour*int64(time.Hour/time.Second), 0).UTC().Format("20060102T15"), part)
}

// partFile is <stem>.txt for part 1 and <stem>-<n>.txt after it.
func partFile(stem string, part int) string {
	if part > 1 {
		stem += "-" + strconv.Itoa(part)
	}
	return stem + ".txt"
}

// snapshot is a copy of the view.
func (r *recorder) snapshot() recView {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.view
}
