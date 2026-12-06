package runner

import (
	"encoding/json"
	"errors"

	"nmb/internal/speedstore"
)

// rawRunner is the runner's member of raw_json (brief M-04a D15): codes and counts only.
type rawRunner struct {
	Class          string  `json:"class"`
	Link           string  `json:"link,omitempty"`
	LinkClass      string  `json:"link_class,omitempty"`
	LinkMetered    bool    `json:"link_metered,omitempty"`
	LinkSource     string  `json:"link_source,omitempty"`
	EngineBytes    *uint64 `json:"engine_bytes,omitempty"`
	CounterBytes   *uint64 `json:"counter_bytes,omitempty"`
	Counter        string  `json:"counter,omitempty"`
	CounterResets  int     `json:"counter_resets,omitempty"`
	CountedBytes   *uint64 `json:"counted_bytes,omitempty"`
	BudgetMaxBytes *uint64 `json:"budget_max_bytes,omitempty"`
	BudgetAfter    bool    `json:"budget_exceeded_after_window,omitempty"`
	TriesCut       bool    `json:"engine_tries_cut,omitempty"`
	EngineRawBad   bool    `json:"engine_raw_invalid,omitempty"`
}

// Counter states of the runner member.
const (
	counterOK         = "ok"
	counterUnreadable = "unreadable"
	linkSourceRoute   = "default_route"
)

// runnerRaw is the runner member of one run.
func runnerRaw(j *job, u *usageRun, budgetAfter bool) rawRunner {
	rr := rawRunner{Class: classCode(j.origin), BudgetAfter: budgetAfter}
	if u == nil {
		return rr
	}
	rr.Link, rr.LinkClass, rr.LinkMetered, rr.LinkSource = u.link, string(u.class), u.metered, linkSourceRoute
	rr.EngineBytes, rr.CountedBytes, rr.BudgetMaxBytes = ptr(u.engine), ptr(u.counted), u.budgetMax
	rr.Counter, rr.CounterResets = counterUnreadable, u.resets
	if u.counter.Known {
		rr.Counter, rr.CounterBytes = counterOK, ptr(u.counter.Bytes)
	}
	return rr
}

// append stores the row with raw_json made of the engine's record and the runner member. A row
// the store refuses as too long is stored again without the record's tries, then without
// raw_json (brief M-04a D15). It returns the row's id and whether it was stored; a row that the
// store refuses whatever is logged.
func (r *Runner) append(j *job, row speedstore.Row, engineRaw []byte, rr rawRunner) (int64, bool) {
	r.setupColumns(j, &row)
	for _, cut := range []bool{false, true} {
		row.RawJSON = rawOf(engineRaw, rr, cut)
		id, err := r.o.Store.Append(row)
		if err == nil {
			return id, true
		}
		if !errors.Is(err, speedstore.ErrBadRow) {
			break
		}
	}
	row.RawJSON = nil
	id, err := r.o.Store.Append(row)
	if err != nil {
		r.logq.add(logLine{level: levelWarn, event: "speed_row_refused"})
		return 0, false
	}
	return id, true
}

// rawOf joins the engine's record (an object; anything else is left out and marked) and the
// runner member; cut drops the record's tries.
func rawOf(engineRaw []byte, rr rawRunner, cut bool) *string {
	m := map[string]json.RawMessage{}
	if len(engineRaw) > 0 && (json.Unmarshal(engineRaw, &m) != nil || m == nil) {
		m = map[string]json.RawMessage{}
		rr.EngineRawBad = true
	}
	if _, has := m["tries"]; cut && has {
		delete(m, "tries")
		rr.TriesCut = true
	}
	b, err := json.Marshal(rr)
	if err != nil {
		return nil
	}
	m["runner"] = b
	out, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return ptr(string(out))
}
