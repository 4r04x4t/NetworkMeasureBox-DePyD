//go:build !router

// Package remote is the owner's switch of the box's own remote shell server (brief P-16): on or
// off, and keys only. nmbd (no right) writes a small request file; the root helper
// nmb-remote-apply reads it as untrusted input, refuses a change that would lock the owner out,
// writes a fixed drop-in, checks the server's effective settings, switches the base's unit and
// keeps the previous state so that an unconfirmed change goes back by itself.
package remote

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Bounds of the request.
const (
	WantMax        = 256
	ConfirmMin     = 60
	ConfirmMax     = 900
	ConfirmDefault = 300
)

// Want is the request nmbd writes: a change (Enabled, KeysOnly, ID, ConfirmS) or the
// confirmation of the pending change with that ID (Confirm).
type Want struct {
	Enabled  bool   `json:"enabled"`
	KeysOnly bool   `json:"keys_only"`
	ID       string `json:"id"`
	ConfirmS int    `json:"confirm_s,omitempty"`
	Confirm  bool   `json:"confirm,omitempty"`
	// Until is reserved for P-05's developer mode and ignored.
	Until int64 `json:"until,omitempty"`
}

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("remote: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex id, a confirm window in bounds.
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !IDOK(w.ID) {
		return Want{}, ErrWant
	}
	if w.ConfirmS == 0 {
		w.ConfirmS = ConfirmDefault
	}
	if w.ConfirmS < ConfirmMin || w.ConfirmS > ConfirmMax {
		return Want{}, ErrWant
	}
	return w, nil
}

// IDOK reports 16 lower-case hex digits.
func IDOK(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := range len(id) {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// State is the switch's state.
type State struct {
	Enabled  bool `json:"enabled"`
	KeysOnly bool `json:"keys_only"`
}

// Status is what the helper publishes for nmbd (read only there).
type Status struct {
	Running      bool   `json:"running"`
	KeysOnly     bool   `json:"keys_only"`
	Accounts     int    `json:"accounts_with_keys"`
	Unit         string `json:"unit"` // "found" or "missing"; never a name of the base's unit
	LastID       string `json:"last_id,omitempty"`
	LastResult   string `json:"last_result,omitempty"` // applied, refused, sshd_rejected, failed, reverted, confirmed
	Reason       string `json:"reason,omitempty"`
	PendingID    string `json:"pending_id,omitempty"`
	PendingUntil int64  `json:"pending_until,omitempty"` // Unix seconds
	Checked      int64  `json:"checked"`
	Seen         string `json:"seen,omitempty"` // sum of the last request handled (the timer reads it again)
}

// Pending is the root side's record of an unconfirmed change: the state to go back to.
type Pending struct {
	ID    string `json:"id"`
	Until int64  `json:"until"`
	Prev  State  `json:"prev"`
}
