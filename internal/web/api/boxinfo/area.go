//go:build !router

// Package boxinfo is "This box" of the general build's web API (package BOXINFO): an owner-only,
// read-only answer that says what the measuring box is (its name, model, system, version,
// uptimes, box id, addresses, data disk, CPU temperature and the services' states) and the
// header's name and network mode. Nothing secret is in it and no MAC address. Every fact is read
// from files nmbd already may open under its sandbox (/proc, /sys, /etc/os-release, the data
// folder through fstatfs) or given by the daemon; nothing is written.
package boxinfo

import (
	"context"
	"errors"
	"net/http"
	"nmb/internal/clock"
	"sync"
	"time"

	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteInfo = "box.info"
	pathInfo  = "/api/box/info"
	// cacheFor: a read within this time of the last one answers the same facts (the data
	// folder's size is a walk).
	cacheFor = 10 * time.Second
	// askBound bounds the whole gathering of one answer.
	askBound = 3 * time.Second
)

// Address is one address of the box with its role (lan, wan, tailscale or other).
type Address struct {
	Role string `json:"role"`
	Link string `json:"link"`
	Addr string `json:"addr"`
}

// Service is one service and its state code (running, stopped, not_answering, or the update's
// own state words).
type Service struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Last  string `json:"last,omitempty"` // how the last attempt ended when it did not end well (update)
}

// Disk is the data folder's file system and the folder's own size (null: not known).
type Disk struct {
	TotalBytes  int64  `json:"total_bytes"`
	FreeBytes   int64  `json:"free_bytes"`
	UsedBytes   int64  `json:"used_bytes"`
	FolderBytes *int64 `json:"folder_bytes"`
}

// Info is the answer. A fact that could not be read is "" or null (shown as not known).
type Info struct {
	Name         string    `json:"name"`
	Hostname     string    `json:"hostname"`
	Model        string    `json:"model"`
	Arch         string    `json:"arch"`
	Cores        int       `json:"cores"`
	RAMTotal     *int64    `json:"ram_total_bytes"`
	RAMAvailable *int64    `json:"ram_available_bytes"`
	OS           string    `json:"os"`
	Kernel       string    `json:"kernel"`
	Version      string    `json:"version"`
	Commit       string    `json:"commit"`
	CommitTS     *int64    `json:"commit_ts"`
	BoxUptimeS   *int64    `json:"box_uptime_s"`
	NmbdUptimeS  int64     `json:"nmbd_uptime_s"`
	BoxID        string    `json:"box_id"`
	Mode         string    `json:"mode"`
	Addresses    []Address `json:"addresses"`
	Disk         *Disk     `json:"data_disk"`
	CPUTempC     *float64  `json:"cpu_temp_c"`
	Services     []Service `json:"services"`
	GeneratedTS  int64     `json:"ts"`
}

// Deps are the area's outside parts.
type Deps struct {
	// Gather builds the facts (fulld: Gatherer.Gather).
	Gather func(ctx context.Context) Info
	// Clock gives the cache's age (wall time) and bounds the gathering.
	Clock clock.Clock
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the box-info area.
type Area struct {
	d    Deps
	mu   sync.Mutex
	last Info
	at   int64
	ok   bool
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Gather == nil || d.Clock == nil {
		return nil, errors.New("boxinfo area: gather and now are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the route: GET, owner only, read rate.
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{ID: RouteInfo, Method: http.MethodGet, Pattern: pathInfo, Role: server.RoleOwner,
		Rate: server.RateRead, Handler: a.serve})
}

func (a *Area) serve(r *server.Request) server.Answer {
	return server.Answer{Status: http.StatusOK, Body: a.Get(r.Ctx)}
}

// Get is the facts, gathered again when the last ones are older than cacheFor. One gathering
// runs at a time; the others wait for it.
func (a *Area) Get(ctx context.Context) Info {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.d.Clock.Wall().UnixMilli()
	if a.ok && now >= a.at && now-a.at < cacheFor.Milliseconds() {
		return a.last
	}
	ctx, cancel := a.d.Clock.WithTimeout(ctx, askBound)
	defer cancel()
	in := a.d.Gather(ctx)
	if in.Addresses == nil {
		in.Addresses = []Address{}
	}
	if in.Services == nil {
		in.Services = []Service{}
	}
	in.GeneratedTS = now
	a.last, a.at, a.ok = in, now, true
	return in
}
