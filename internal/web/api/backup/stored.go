//go:build !router

package backup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"nmb/internal/web/server"
)

// Stored backups and the factory reset (brief GAPS 1). Up to MaxStored archives are kept in
// nmbd's state folder under fixed slot names; the browser names a slot number, never a file. A
// stored archive is always made without secrets: a copy that stays on the box must not widen
// where root's secret values lie.

// Route ids, limits and the reset's typed confirmation.
const (
	RouteStoredList   = "backup.stored.list"
	RouteStoredSave   = "backup.stored.save"
	RouteStoredGet    = "backup.stored.get"
	RouteStoredDelete = "backup.stored.delete"
	RouteReset        = "backup.reset"
	MaxStored         = 5
	ResetWord         = "RESET"
	memberSlot        = "slot"
	auditStored       = "web_backup_stored"
	auditStoredDelete = "web_backup_stored_deleted"
	auditReset        = "web_factory_reset"
)

// ErrMissing is what a Files.Read answers for a slot with no file.
var ErrMissing = errors.New("backup: no such stored file")

// Files is the state folder's stored backups, by name (SlotName).
type Files interface {
	Read(name string) ([]byte, error) // ErrMissing when there is none
	Write(name string, data []byte) error
	Remove(name string) error // a missing file is no error
}

// Reset is what a factory reset may erase besides the override file.
type Reset struct {
	// EraseHistory marks the history for erasing at nmbd's next start; nil: not offered.
	EraseHistory func() error
	// PageFiles removes the other settings the page keeps in the state folder (dynamic DNS);
	// nil: none.
	PageFiles func() error
}

// SlotName is the file name of slot i (1..MaxStored).
func SlotName(i int) string { return "backup-" + strconv.Itoa(i) + ".json" }

// StoredEntry is one row of the list.
type StoredEntry struct {
	Slot  int      `json:"slot"`
	Made  int64    `json:"made_ts"`
	Bytes int      `json:"bytes"`
	Parts []string `json:"parts"`
}

func (a *Area) storedRoutes() []server.Route {
	slot := []server.Field{{Name: memberSlot, Kind: server.KindInt, Required: true, Min: 1, Max: MaxStored}}
	return []server.Route{
		{ID: RouteStoredList, Method: http.MethodGet, Pattern: base + "/stored", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStoredList},
		{ID: RouteStoredSave, Method: http.MethodPost, Pattern: base + "/stored/save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Handler: a.serveStoredSave},
		{ID: RouteStoredGet, Method: http.MethodPost, Pattern: base + "/stored/get", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Body: slot, Handler: a.serveStoredGet},
		{ID: RouteStoredDelete, Method: http.MethodPost, Pattern: base + "/stored/delete", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Body: slot, Handler: a.serveStoredDelete},
		{ID: RouteReset, Method: http.MethodPost, Pattern: base + "/reset", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 1024,
			Body: []server.Field{{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword},
				{Name: "confirm", Kind: server.KindStr, Required: true, Min: 1, Max: 16},
				{Name: "history", Kind: server.KindBool}, {Name: "stored", Kind: server.KindBool}}, Handler: a.serveReset},
	}
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the stored backups cannot be read or written"}}
}

// stored reads every slot; a slot whose file is missing or not an archive is absent.
func (a *Area) stored() ([]StoredEntry, error) {
	out := []StoredEntry{}
	for i := 1; i <= MaxStored; i++ {
		b, err := a.d.Files.Read(SlotName(i))
		if errors.Is(err, ErrMissing) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ar, err := Parse(b)
		if err != nil {
			continue
		}
		out = append(out, StoredEntry{Slot: i, Made: ar.Made, Bytes: len(b), Parts: ar.parts()})
	}
	return out, nil
}

func (ar Archive) parts() []string {
	out := []string{}
	for _, p := range []struct {
		name string
		have bool
	}{{partConfig, ar.Config != nil}, {partOverrides, ar.Overrides != nil}, {partAdblock, ar.Adblock != nil}, {partWG, ar.WG != nil}} {
		if p.have {
			out = append(out, p.name)
		}
	}
	return out
}

func (a *Area) serveStoredList(*server.Request) server.Answer {
	if a.d.Files == nil {
		return unavailable()
	}
	l, err := a.stored()
	if err != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string]any{"max": MaxStored, "stored": l}}
}

// freeSlot is the first empty slot, else the one with the oldest archive.
func freeSlot(l []StoredEntry) int {
	used := map[int]bool{}
	oldest := 0
	var made int64
	for _, e := range l {
		used[e.Slot] = true
		if oldest == 0 || e.Made < made {
			oldest, made = e.Slot, e.Made
		}
	}
	for i := 1; i <= MaxStored; i++ {
		if !used[i] {
			return i
		}
	}
	return oldest
}

func (a *Area) serveStoredSave(r *server.Request) server.Answer {
	slot, err := a.SaveStored(r.Ctx, RouteStoredSave)
	if err != nil {
		return unavailable()
	}
	l, err := a.stored()
	if err != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string]any{"slot": slot, "max": MaxStored, "stored": l}}
}

// StoredList is the stored backups (the bot's backup.list; package BOTP).
func (a *Area) StoredList() ([]StoredEntry, error) {
	if a.d.Files == nil {
		return nil, errNoFiles
	}
	return a.stored()
}

// SaveStored stores a backup without secrets in the first free slot (else the oldest's) and
// audits it with by (the route or verb that asked); the slot it took.
func (a *Area) SaveStored(ctx context.Context, by string) (int, error) {
	l, err := a.StoredList()
	if err != nil {
		return 0, err
	}
	slot := freeSlot(l)
	b, err := json.Marshal(a.snapshot(ctx, false))
	if err == nil && len(b) > MaxArchive {
		err = errTooLarge
	}
	if err == nil {
		err = a.d.Files.Write(SlotName(slot), b)
	}
	if err != nil {
		return 0, err
	}
	a.audit(auditStored, by, strconv.Itoa(slot))
	return slot, nil
}

// Errors of the stored backups.
var (
	errNoFiles  = errors.New("backup: no stored backups on this box")
	errTooLarge = errors.New("backup: the archive is too large")
)

func (a *Area) serveStoredGet(r *server.Request) server.Answer {
	if a.d.Files == nil {
		return unavailable()
	}
	b, err := a.d.Files.Read(SlotName(int(r.Body.Int(memberSlot))))
	if errors.Is(err, ErrMissing) {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no backup in this slot"}}
	}
	if err != nil {
		return unavailable()
	}
	ar, err := Parse(b)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no backup in this slot"}}
	}
	return server.Answer{Body: ar}
}

func (a *Area) serveStoredDelete(r *server.Request) server.Answer {
	if a.d.Files == nil {
		return unavailable()
	}
	slot := int(r.Body.Int(memberSlot))
	if a.d.Files.Remove(SlotName(slot)) != nil {
		return unavailable()
	}
	a.audit(auditStoredDelete, RouteStoredDelete, strconv.Itoa(slot))
	l, err := a.stored()
	if err != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string]any{"max": MaxStored, "stored": l}}
}

// ResetResult is the reset's answer: each part's result ("done", "failed", "at_restart",
// "skipped").
type ResetResult struct {
	Overrides string `json:"overrides"`
	History   string `json:"history"`
	Stored    string `json:"stored"`
}

func (a *Area) serveReset(r *server.Request) server.Answer {
	if r.Body.Str("confirm") != ResetWord {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "type the confirmation word",
			Issues: []server.Issue{{Field: "confirm", Code: server.CodeInvalid}}}}
	}
	if refusal := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); refusal != nil {
		return server.Answer{Err: refusal}
	}
	res := ResetResult{Overrides: "failed", History: "skipped", Stored: "skipped"}
	pages := a.d.Reset.PageFiles == nil || a.d.Reset.PageFiles() == nil
	if a.d.WriteOverrides != nil && a.d.WriteOverrides("") == nil && pages {
		res.Overrides = "done"
	}
	if r.Body.Bool("history") {
		res.History = "failed"
		if a.d.Reset.EraseHistory != nil && a.d.Reset.EraseHistory() == nil {
			res.History = "at_restart"
		}
	}
	if r.Body.Bool("stored") {
		res.Stored = a.removeStored()
	}
	a.audit(auditReset, RouteReset, "overrides:"+res.Overrides, "history:"+res.History, "stored:"+res.Stored)
	return server.Answer{Body: res}
}

func (a *Area) removeStored() string {
	if a.d.Files == nil {
		return "failed"
	}
	for i := 1; i <= MaxStored; i++ {
		if a.d.Files.Remove(SlotName(i)) != nil {
			return "failed"
		}
	}
	return "done"
}
