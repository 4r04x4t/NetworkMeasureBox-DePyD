//go:build !router

// Package drivers is the route /api/system/drivers (package GAPS-4 item 6; Python's
// /api/system/drivers): the hardware network interfaces with their bus, ids and bound driver
// (read from sysfs by package netdrivers), and the maintenance helper's report of the firmware
// files the kernel did not find and the devices no driver took. Read-only, owner only.
package drivers

import (
	"errors"
	"net/http"

	"nmb/internal/maint"
	"nmb/internal/netdrivers"
	"nmb/internal/web/server"
)

// RouteGet is the route's id.
const RouteGet = "system.drivers.get"

// Deps are the area's sources.
type Deps struct {
	Ifaces func() []netdrivers.Iface
	// Report is the maintenance helper's driver report; false: not readable.
	Report func() (maint.Drivers, bool)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the drivers area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Ifaces == nil || d.Report == nil {
		return nil, errors.New("drivers area: interfaces and report are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the route.
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{ID: RouteGet, Method: http.MethodGet, Pattern: "/api/system/drivers", Role: server.RoleOwner,
		Rate: server.RateRead, Handler: a.serveGet})
}

// View is the route's answer.
type View struct {
	Interfaces      []netdrivers.Iface `json:"interfaces"`
	Known           bool               `json:"report_known"`
	MissingFirmware []string           `json:"missing_firmware"`
	Unbound         []maint.Device     `json:"unbound"`
}

func (a *Area) serveGet(*server.Request) server.Answer {
	v := View{Interfaces: a.d.Ifaces(), MissingFirmware: []string{}, Unbound: []maint.Device{}}
	if v.Interfaces == nil {
		v.Interfaces = []netdrivers.Iface{}
	}
	if rep, ok := a.d.Report(); ok {
		v.Known = true
		if rep.MissingFirmware != nil {
			v.MissingFirmware = rep.MissingFirmware
		}
		if rep.Unbound != nil {
			v.Unbound = rep.Unbound
		}
	}
	return server.Answer{Body: v}
}
