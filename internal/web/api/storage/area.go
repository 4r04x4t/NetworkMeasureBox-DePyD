//go:build !router

// Package storage is the storage area of the general build's web API (package HEAL-STORE,
// Python /api/storage/status and /api/storage/cleanup): the disk of nmbd's state folder, the
// size of its stores, the owner's [storage] settings as stored, and a cleanup now. Owner only.
// The settings are saved through the settings area (/api/config, current password), never here.
// The cleanup deletes rows of nmbd's own history database by its retention; it removes no file
// and reaches nothing outside the daemon's state folder.
package storage

import (
	"context"
	"errors"
	"net/http"
	"nmb/internal/clock"
	"strconv"
	"time"

	"nmb/internal/web/api/boxinfo"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet     = "system.storage.get"
	RouteCleanup = "system.storage.cleanup"
	RoutePurge   = "system.storage.purge"
	base         = "/api/system/storage"
	auditEvent   = "web_storage_cleanup"
	auditPurge   = "web_storage_purge"
	// cleanupWait bounds one cleanup (the store's prune is batched; a large table takes seconds).
	cleanupWait = 60 * time.Second
)

// Cleanup results (states, never text).
const (
	ResultDone      = "done"
	ResultNotSynced = "clock_not_synced" // nothing deleted by age: the clock is not synchronised
)

// Settings are the owner's [storage] keys as stored; nil: not set (the spec's value holds).
type Settings struct {
	KeepDays    *int64 `json:"keep_days"`
	MinFreeMB   *int64 `json:"min_free_mb"`
	AutoCleanup *bool  `json:"auto_cleanup"`
}

// Store is one of the daemon's stores and its folder's size; nil: not read.
type Store struct {
	Name  string `json:"name"`
	Bytes *int64 `json:"bytes"`
}

// Cleaned is what one cleanup did: rows deleted per table, and whether the clock allowed
// deleting by age.
type Cleaned struct {
	Deleted map[string]int64
	Synced  bool
}

// Deps are the area's outside parts.
type Deps struct {
	Disk     func() *boxinfo.Disk // the state folder's file system; nil: not read
	Stores   func() []Store
	Settings func() Settings
	// Cleanup runs the history database's cleanup now; nil: no database (the route answers
	// unavailable).
	Cleanup func(ctx context.Context) (Cleaned, error)
	// Purge deletes history rows older than days; nil: unavailable.
	Purge func(ctx context.Context, days int) (Cleaned, error)
	Clock clock.Clock // the view's time and the cleanup's bound
	Audit func(event string, names []string)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the storage area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Disk == nil || d.Stores == nil || d.Settings == nil || d.Clock == nil {
		return nil, errors.New("storage area: disk, stores, settings and clock are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	yes := server.Field{Name: "confirm", Kind: server.KindEnum, Enum: []string{"YES"}, Required: true}
	purge := server.Field{Name: "confirm", Kind: server.KindEnum, Enum: []string{"PURGE"}, Required: true}
	days := server.Field{Name: "days", Kind: server.KindInt, Required: true, Min: 1, Max: 3650}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteCleanup, Method: http.MethodPost, Pattern: base + "/cleanup", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: 64, Body: []server.Field{yes}, Handler: a.serveCleanup},
		{ID: RoutePurge, Method: http.MethodPost, Pattern: base + "/purge", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: 128, Body: []server.Field{purge, days}, Handler: a.servePurge},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// View is the page's record.
type View struct {
	Disk     *boxinfo.Disk `json:"disk"`
	Stores   []Store       `json:"stores"`
	Settings Settings      `json:"settings"`
	Cleanup  bool          `json:"cleanup"` // a cleanup can be asked for
	Purge    bool          `json:"purge"`   // an age purge can be asked for
	Now      int64         `json:"now"`
}

func (a *Area) view() View {
	st := a.d.Stores()
	if st == nil {
		st = []Store{}
	}
	return View{Disk: a.d.Disk(), Stores: st, Settings: a.d.Settings(),
		Cleanup: a.d.Cleanup != nil, Purge: a.d.Purge != nil, Now: a.d.Clock.Wall().Unix()}
}

func (a *Area) serveGet(*server.Request) server.Answer { return server.Answer{Body: a.view()} }

// CleanupAnswer is the cleanup's answer.
type CleanupAnswer struct {
	Result  string           `json:"result"`
	Deleted map[string]int64 `json:"deleted"`
	View    View             `json:"view"`
}

func (a *Area) finishClean(c Cleaned, err error, event string, names []string) server.Answer {
	if a.d.Audit != nil {
		a.d.Audit(event, names)
	}
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the cleanup did not finish"}}
	}
	res := ResultDone
	if !c.Synced {
		res = ResultNotSynced
	}
	if c.Deleted == nil {
		c.Deleted = map[string]int64{}
	}
	return server.Answer{Body: CleanupAnswer{Result: res, Deleted: c.Deleted, View: a.view()}}
}

func (a *Area) serveCleanup(r *server.Request) server.Answer {
	if a.d.Cleanup == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no history database"}}
	}
	ctx, cancel := a.d.Clock.WithTimeout(r.Ctx, cleanupWait)
	defer cancel()
	c, err := a.d.Cleanup(ctx)
	return a.finishClean(c, err, auditEvent, nil)
}

func (a *Area) servePurge(r *server.Request) server.Answer {
	if a.d.Purge == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no history database"}}
	}
	days := int(r.Body.Int("days"))
	ctx, cancel := a.d.Clock.WithTimeout(r.Ctx, cleanupWait)
	defer cancel()
	c, err := a.d.Purge(ctx, days)
	return a.finishClean(c, err, auditPurge, []string{strconv.Itoa(days)})
}
