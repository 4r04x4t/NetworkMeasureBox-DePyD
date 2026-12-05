//go:build !router

package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"

	obslog "nmb/internal/obs/log"
)

// The update helper's log ring (package SMALLGAPS a): nmb-update-apply is a oneshot without a
// socket, so its structured lines (svclog, scrubbed when written) are also kept in a bounded
// file in the staging folder, LogName, which nmbd reads read-only for the Logs page. The helper
// runs as root in a folder nmbd can write: it opens nothing by a path that can leave the folder
// (os.Root), takes only a regular file (O_NONBLOCK: a planted FIFO cannot block it), and
// replaces the file by a rename of a new one it made itself (O_EXCL).
const (
	LogName     = "update_log.jsonl"
	LogMaxLines = 400
	LogMaxBytes = 128 << 10
	lineMax     = 8 << 10
)

// LogRing is the writer side: an io.Writer of whole log lines.
type LogRing struct {
	Dir string
	mu  sync.Mutex
}

// Write appends the lines of p to the file and keeps the newest LogMaxLines within LogMaxBytes.
// A failure loses the lines, never the update: it always reports len(p).
func (r *LogRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	root, err := os.OpenRoot(r.Dir)
	if err != nil {
		return len(p), nil
	}
	defer func() { _ = root.Close() }()
	old, _ := readRegular(root, LogName, LogMaxBytes)
	lines := append(splitLines(old), splitLines(p)...)
	lines = trimLines(lines)
	_ = replaceFile(root, LogName, bytes.Join(lines, nil), 0o644)
	return len(p), nil
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	for _, l := range bytes.SplitAfter(b, []byte{'\n'}) {
		if len(l) > 1 && len(l) <= lineMax && l[len(l)-1] == '\n' && json.Valid(l) {
			out = append(out, l)
		}
	}
	return out
}

func trimLines(lines [][]byte) [][]byte {
	if len(lines) > LogMaxLines {
		lines = lines[len(lines)-LogMaxLines:]
	}
	total := 0
	for _, l := range lines {
		total += len(l)
	}
	for len(lines) > 0 && total > LogMaxBytes {
		total -= len(lines[0])
		lines = lines[1:]
	}
	return lines
}

// readRegular reads a regular file of the folder, at most max bytes.
func readRegular(root *os.Root, name string, max int64) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("update log: not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("update log: too large")
	}
	return b, nil
}

// replaceFile writes a new file and renames it over name.
func replaceFile(root *os.Root, name string, b []byte, mode os.FileMode) error {
	tmp := name + ".tmp"
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// TailLog is nmbd's read: the newest lines at or above minLevel ("" or "all": every level) whose
// text holds q (case-insensitive), at most limit (0: 200). false: the folder cannot be read or a
// filter value is invalid. No ring file yet is an empty page.
func TailLog(dir, minLevel, q string, limit int) (obslog.Page, bool) {
	if limit < 0 || limit > 500 || len(q) > 64 {
		return obslog.Page{}, false
	}
	if limit == 0 {
		limit = 200
	}
	min, all, ok := levelFilter(minLevel)
	if !ok {
		return obslog.Page{}, false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return obslog.Page{}, false
	}
	defer func() { _ = root.Close() }()
	b, err := readRegular(root, LogName, LogMaxBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return obslog.Page{}, false
	}
	pg := obslog.Page{Records: []json.RawMessage{}}
	q = strings.ToLower(q)
	for _, l := range splitLines(b) {
		if logLineWanted(l, min, all, q) {
			pg.Records = append(pg.Records, json.RawMessage(bytes.TrimRight(l, "\n")))
		}
	}
	if len(pg.Records) > limit {
		pg.Records, pg.More = pg.Records[len(pg.Records)-limit:], true
	}
	return pg, true
}

// levelFilter reads TailLog's minLevel: all is true for "" and "all"; ok false for an unknown level.
func levelFilter(minLevel string) (min obslog.Level, all, ok bool) {
	if minLevel == "" || minLevel == "all" {
		return 0, true, true
	}
	min, ok = obslog.ParseLevel(minLevel)
	return min, false, ok
}

// logLineWanted is true for a record line with a known level at or above min (any when all) whose
// text holds q (already lower case; "" matches every line).
func logLineWanted(l []byte, min obslog.Level, all bool, q string) bool {
	var h struct {
		Level string `json:"level"`
	}
	if json.Unmarshal(l, &h) != nil {
		return false
	}
	lv, ok := obslog.ParseLevel(h.Level)
	return ok && (all || lv >= min) && (q == "" || strings.Contains(strings.ToLower(string(l)), q))
}
