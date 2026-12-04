//go:build !router

package ooni

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// ReportsDir is where nmb-ooni.service writes the reports (StateDirectory=nmb-ooni/reports,
// group nmbd, 0750; files 0640): nmbd reads them, never writes.
const ReportsDir = "/var/lib/nmb-ooni/reports"

// The outcome of a run (data, never text).
const (
	RunOK        = "ok"        // every experiment exited 0
	RunFailed    = "failed"    // an experiment exited otherwise or did not start
	RunTimeout   = "timeout"   // the run's time bound ended it
	RunCancelled = "cancelled" // the service stopped
	runSuffix    = ".run.json"
	runMetaMax   = 1024
	idLayout     = "20060102T150405Z"
)

// Run is one run's record, written by the service when the run ends.
type Run struct {
	ID      string   `json:"id"`
	Groups  []string `json:"groups"`
	Target  bool     `json:"target"` // the owner's own URL instead of OONI's list
	Upload  bool     `json:"upload"`
	Outcome string   `json:"outcome"`
	Started string   `json:"started_utc"`
	Ended   string   `json:"ended_utc"`
	Version string   `json:"version"`
}

var (
	errRun = errors.New("ooni: run record refused")
	reID   = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
)

// RunID is the run's id: its start in UTC to the second.
func RunID(at time.Time) string { return at.UTC().Format(idLayout) }

// ValidID reports a run id.
func ValidID(id string) bool {
	_, err := time.Parse(idLayout, id)
	return err == nil && reID.MatchString(id)
}

// ReportName is one experiment's report file of a run.
func ReportName(id, experiment string) string { return id + "-" + experiment + ".jsonl" }

// RunName is a run's record file.
func RunName(id string) string { return id + runSuffix }

// ValidGroups reports 1-4 known groups, each once.
func ValidGroups(gs []string) bool {
	if len(gs) < 1 || len(gs) > len(Groups()) {
		return false
	}
	for i, g := range gs {
		if _, ok := Experiments(g); !ok || slices.Contains(gs[:i], g) {
			return false
		}
	}
	return true
}

// ParseRun reads a run record strictly.
func ParseRun(b []byte) (Run, error) {
	if len(b) == 0 || len(b) > runMetaMax {
		return Run{}, errRun
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Run
	if err := dec.Decode(&r); err != nil || dec.More() || !ValidID(r.ID) || !ValidGroups(r.Groups) {
		return Run{}, errRun
	}
	switch r.Outcome {
	case RunOK, RunFailed, RunTimeout, RunCancelled:
	default:
		return Run{}, errRun
	}
	for _, t := range []string{r.Started, r.Ended} {
		if _, err := time.Parse(time.RFC3339, t); err != nil {
			return Run{}, errRun
		}
	}
	if len(r.Version) > 32 || !printable(r.Version) {
		return Run{}, errRun
	}
	return r, nil
}

// Folder is the reports folder as nmbd reads it.
type Folder struct{ Path string }

// Runs are the finished runs, newest first, at most max.
func (f Folder) Runs(max int) ([]Run, error) {
	ents, err := os.ReadDir(f.Path)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range ents {
		if id, ok := strings.CutSuffix(e.Name(), runSuffix); ok && ValidID(id) && e.Type().IsRegular() {
			ids = append(ids, id)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	var out []Run
	for _, id := range ids {
		if len(out) == max {
			break
		}
		b, err := f.read(RunName(id), runMetaMax)
		if err != nil {
			continue
		}
		if r, err := ParseRun(b); err == nil && r.ID == id {
			out = append(out, r)
		}
	}
	return out, nil
}

// Measurements are a run's measurements, its experiments in order; a missing file is an
// experiment that wrote nothing, a refused one fails the read.
func (f Folder) Measurements(r Run) ([]Measurement, error) {
	var out []Measurement
	for _, g := range r.Groups {
		exps, _ := Experiments(g)
		for _, e := range exps {
			b, err := f.read(ReportName(r.ID, e), FileMax)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			ms, err := ParseReport(bytes.NewReader(b))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", e, err)
			}
			out = append(out, ms...)
			if len(out) > MeasurementMax {
				return nil, errLine
			}
		}
	}
	return out, nil
}

// read opens name in the folder only (no link), a regular file of at most max bytes.
func (f Folder) read(name string, max int64) ([]byte, error) {
	if filepath.Base(name) != name {
		return nil, errRun
	}
	fh, err := os.OpenFile(filepath.Join(f.Path, name), os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- a checked name in the fixed folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = fh.Close() }()
	if fi, err := fh.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > max {
		return nil, errRun
	}
	b, err := io.ReadAll(io.LimitReader(fh, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errRun
	}
	return b, nil
}
