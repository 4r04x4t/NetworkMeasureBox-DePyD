package auditlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/collector/wire"
	"nmb/internal/obs/remote"
)

// errBroken is a stored chain that cannot be continued: a new chain starts.
var errBroken = errors.New("auditlog: stored chain unreadable")

// resume continues the stored chain: its id file and its last segment, whose records must link.
func (l *Log) resume() error {
	id, err := l.readChainID()
	if err != nil {
		return err
	}
	segs, err := l.segments()
	if err != nil {
		return err
	}
	l.chain = id
	l.chainID.Store(id)
	if len(segs) == 0 {
		return nil // a chain made but nothing written yet
	}
	last := segs[len(segs)-1]
	seq, hash, size, err := l.verifySegment(segName(last))
	if err != nil {
		return err
	}
	l.seg, l.seq, l.prev, l.size = last, seq, hash, size
	return nil
}

func (l *Log) readChainID() (string, error) {
	f, err := l.root.Open(chainFile)
	if err != nil {
		return "", errors.Join(errBroken, err)
	}
	defer f.Close()
	var buf [wire.ChainIDLen + 2]byte
	n, _ := f.Read(buf[:])
	id := strings.TrimSuffix(string(buf[:n]), "\n")
	if !wire.ChainIDValid([]byte(id)) {
		return "", errBroken
	}
	return id, nil
}

// verifySegment reads one segment and checks that each record links to the one before; it gives
// the last record's seq and hash and the file's size. An empty segment is broken: the chain
// never leaves one behind.
func (l *Log) verifySegment(name string) (int64, string, int64, error) {
	f, err := l.root.Open(name)
	if err != nil {
		return 0, "", 0, errors.Join(errBroken, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), LineMax+1)
	var seq, size int64
	prev := ""
	for sc.Scan() {
		line := sc.Bytes()
		r, ok := parseRecord(line)
		if !ok || (seq != 0 && (r.Seq != seq+1 || r.Prev != prev)) {
			return 0, "", 0, errBroken
		}
		seq, prev, size = r.Seq, r.Hash, size+int64(len(line))+1
	}
	if sc.Err() != nil || seq == 0 {
		return 0, "", 0, errBroken
	}
	return seq, prev, size, nil
}

// parseRecord reads seq, prev and hash of one line and checks its hash.
func parseRecord(line []byte) (record, bool) {
	var r record
	if json.Unmarshal(line, &r) != nil || r.Seq < 1 || !wire.AuditHashOK(line, r.Hash) || len(r.Prev) != wire.AuditHashLen {
		return record{}, false
	}
	return r, true
}

// segments are the numbers of the stored segments, ascending.
func (l *Log) segments() ([]int, error) {
	ents, err := fs.ReadDir(l.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("auditlog: list: %w", err)
	}
	var out []int
	for _, e := range ents {
		if n, ok := segNumber(e.Name()); ok && e.Type().IsRegular() {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

func segNumber(name string) (int, bool) {
	s, ok := strings.CutSuffix(name, segSuffix)
	if !ok || s == "" || s[0] == '0' || len(s) > 9 {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && strconv.Itoa(n) == s
}

// newChain keeps the stored segments as old-<n>.jsonl (replacing an earlier old set), makes a
// new id and stores it (0600), and starts at seq 1.
func (l *Log) newChain() error {
	if err := l.retire(); err != nil {
		return err
	}
	id, err := remote.NewAuditChainID(l.d.Random)
	if err != nil {
		return fmt.Errorf("auditlog: chain id: %w", err)
	}
	if err := l.writeFile(chainFile, []byte(id+"\n")); err != nil {
		return err
	}
	l.chain, l.seq, l.prev, l.seg, l.size = id, 0, wire.ZeroHash, 0, 0
	l.chainID.Store(id)
	return nil
}

// retire renames the segments of the chain being replaced.
func (l *Log) retire() error {
	ents, err := fs.ReadDir(l.root.FS(), ".")
	if err != nil {
		return fmt.Errorf("auditlog: list: %w", err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), oldPrefix) {
			if err := l.root.Remove(e.Name()); err != nil {
				return fmt.Errorf("auditlog: drop old: %w", err)
			}
		}
	}
	segs, err := l.segments()
	if err != nil {
		return err
	}
	for _, n := range segs {
		if err := l.root.Rename(segName(n), oldPrefix+segName(n)); err != nil {
			return fmt.Errorf("auditlog: keep old: %w", err)
		}
	}
	return nil
}

// writeFile replaces a small file through a temporary one.
func (l *Log) writeFile(name string, data []byte) error {
	tmp := "." + name + ".tmp"
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return fmt.Errorf("auditlog: write %s: %w", name, err)
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = l.root.Rename(tmp, name)
	}
	if err != nil {
		return fmt.Errorf("auditlog: write %s: %w", name, err)
	}
	return nil
}

// writeLine appends one record and its newline, synced.
func (l *Log) writeLine(name string, line []byte) error {
	f, err := l.root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, fileMode)
	if err != nil {
		return fmt.Errorf("auditlog: open segment: %w", err)
	}
	_, err = f.Write(append(bytes.Clone(line), '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("auditlog: write segment: %w", err)
	}
	return nil
}

// rotate starts the next segment with segment_start (prev: the last hash before it), then drops
// the oldest segments past KeepMax, each with a check record naming it (F-04c 3.8.2). The caller
// holds mu.
func (l *Log) rotate() error {
	first := l.seg == 0
	l.seg++
	l.size = 0
	if !first {
		vals := map[string]any{"segment": segName(l.seg), "last_hash": l.prev}
		if _, err := l.appendLocked(Entry{Actor: KindBox, ActorKind: KindBox, Action: ActionSegmentStart, Values: vals}, false); err != nil {
			return err
		}
	}
	return l.dropOld()
}

func (l *Log) dropOld() error {
	segs, err := l.segments()
	if err != nil {
		return err
	}
	total, sizes := int64(0), make([]int64, len(segs))
	for i, n := range segs {
		if fi, err := l.root.Stat(segName(n)); err == nil {
			sizes[i] = fi.Size()
			total += fi.Size()
		}
	}
	for i := 0; total > l.d.KeepMax && i < len(segs)-1; i++ {
		_, last, _, err := l.verifySegment(segName(segs[i]))
		if err != nil {
			last = ""
		}
		if err := l.root.Remove(segName(segs[i])); err != nil {
			return fmt.Errorf("auditlog: drop segment: %w", err)
		}
		total -= sizes[i]
		vals := map[string]any{"result": "ok", "dropped": segName(segs[i]), "last_hash": last}
		if _, err := l.appendLocked(Entry{Actor: KindBox, ActorKind: KindBox, Action: ActionCheck, Values: vals}, false); err != nil {
			return err
		}
	}
	return nil
}

func hashOf(line []byte) string {
	var r struct {
		Hash string `json:"hash"`
	}
	_ = json.Unmarshal(line, &r) // a line seal made
	return r.Hash
}
