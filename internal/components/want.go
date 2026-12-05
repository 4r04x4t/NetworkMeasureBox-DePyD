//go:build !router

package components

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Actions. Every other word is refused.
const (
	ActInstall = "install"
	ActRemove  = "remove"
	ActEnable  = "enable"
	ActDisable = "disable"
	ActRefresh = "refresh" // the states only; takes no component
)

// Actions is the allow list of the web route.
var Actions = []string{ActInstall, ActRemove, ActEnable, ActDisable}

// Bounds of a request.
const (
	WantMax = 256
	MaxAgeS = 120 // a request older than this (or this far ahead) is stale
)

// Want is the request nmbd writes.
type Want struct {
	Action string `json:"action"`
	ID     string `json:"component,omitempty"`
	RID    string `json:"id"`
	At     int64  `json:"at"`
}

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("components: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex request id, a known action and a catalog id the action may take.
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !idOK(w.RID) || w.At <= 0 {
		return Want{}, ErrWant
	}
	if w.Action == ActRefresh {
		if w.ID != "" {
			return Want{}, ErrWant
		}
		return w, nil
	}
	c, ok := Lookup(w.ID)
	if !ok || !c.Installable() || !actionOK(w.Action) {
		return Want{}, ErrWant
	}
	return w, nil
}

func actionOK(a string) bool {
	for _, x := range Actions {
		if a == x {
			return true
		}
	}
	return false
}

func idOK(id string) bool {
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

// States of a component. Words, never shown text.
const (
	StNotInstalled = "not_installed"
	StInstalled    = "installed"
	StRunning      = "running"
	StNeedsRestart = "needs_restart"
)

// Outcomes of a request.
const (
	OutOK      = "ok"
	OutRefused = "refused"
	OutStale   = "stale"
	OutFailed  = "failed"
)

// Item is one component's state as the helper saw it.
type Item struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Enabled bool   `json:"enabled"`
	Program *bool  `json:"program,omitempty"` // the needed outside program is there (absent: none needed)
}

// Report is what the helper publishes (state.json, 0644) after every request.
type Report struct {
	RID     string `json:"id"`
	Action  string `json:"action"`
	ID      string `json:"component,omitempty"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Backup  string `json:"backup,omitempty"` // the backup folder's name
	Done    int64  `json:"done"`
	Family  string `json:"family"`
	Items   []Item `json:"items"`
}
