package migrate

import (
	"errors"
	"strings"
)

// Change is one correction: Python's (field, old, new, reason) tuple (corrections.py).
type Change struct {
	Field    string
	Old, New Value
	Reason   string
}

// AddrRules are C-05's address tests, passed in (brief 2.10: GlobalIP/IsLocalIP keep Python's
// netaddr rules). IsGlobal(s) is Python's global_ip(s) is not None.
type AddrRules struct {
	IsGlobal func(string) bool
	IsLocal  func(string) bool
}

// ErrNoAddrRules is returned when a pass is called without both address tests.
var ErrNoAddrRules = errors.New("migrate: address rules missing")

func (a AddrRules) ok() bool { return a.IsGlobal != nil && a.IsLocal != nil }

// Pass markers (kv keys, corrections.py MARKER, MARKER_B, MARKER_C) and the batch size.
const (
	MarkerA   = "data_correction_2026_11_10"
	MarkerB   = "data_correction_2026_11_10b"
	MarkerC   = "data_correction_2026_11_10c"
	BatchRows = 300
)

// CloudflareFixMS is Python's CLOUDFLARE_FIX_MS (open question Q-C1 of the brief: it is the
// moment one box got the fix, kept as Python has it until the owner decides).
const CloudflareFixMS int64 = 1794313356000

// collector gathers the changes of one row with the fix() rule of its pass.
type collector struct {
	row Row
	out []Change
	// nullOldFires is pass B/C's rule (old or new not NULL); pass A needs old not NULL.
	nullOldFires bool
}

func (c *collector) fix(field string, nv Value, reason string) {
	old, ok := c.row[field]
	if !ok || Equal(old, nv) {
		return
	}
	if old.IsNull() && (!c.nullOldFires || nv.IsNull()) {
		return
	}
	c.out = append(c.out, Change{field, old, nv, reason})
}

// direct appends without fix(), as Python's out.append; the old value is always NULL.
func (c *collector) direct(field string, nv Value, reason string) {
	c.out = append(c.out, Change{field, NullV(), nv, reason})
}

func (r Row) engine() string { return strings.ToLower(r.text("engine")) }

// text is Python's (row[f] or "") for a text cell; other kinds read as their str().
func (r Row) text(f string) string {
	v := r[f]
	if !v.Truthy() {
		return ""
	}
	s, _ := v.Str()
	return s
}

func (r Row) is(f, s string) bool { return Equal(r[f], TextV(s)) }

func (r Row) hasPrefix(f string, prefixes ...string) bool {
	v := r[f]
	if v.K != Text {
		return false // isinstance(..., str)
	}
	for _, p := range prefixes {
		if strings.HasPrefix(v.S, p) {
			return true
		}
	}
	return false
}

// tsBefore is Python's (row["ts"] or 0) < CLOUDFLARE_FIX_MS.
func (r Row) tsBefore(limit int64) (bool, error) {
	v := r["ts"]
	if !v.Truthy() {
		return 0 < limit, nil
	}
	switch v.K {
	case Int:
		return v.I < limit, nil
	case Float:
		return v.F < float64(limit), nil
	}
	return false, ErrNotNumber
}

// idleMS is Python's row["ping_us"] / 1000.0.
func (r Row) idleMS() (float64, error) {
	f, err := r["ping_us"].Float64()
	return f / msPerUs, err
}

const msPerUs = 1000.0
