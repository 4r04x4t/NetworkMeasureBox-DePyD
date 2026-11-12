// Package fakesys holds the capability profiles of the test bed (brief F-06 5.2.4,
// REQ-WP-0154): one profile per column of the F-04d 4.12 capability table, each a set of facts,
// a tool table and an init system taken from an image record, and a small file tree a test can
// lay out under its own folder. A fact the record does not determine is absent ("nd"), never an
// invented value. The fixtures of F-04a and F-04c (mount table, users, watchdog, journal, FailFS,
// Recorder) are part F-06f.
//
// Absolute paths in this package are names inside fixture trees; nothing on the host is opened.
package fakesys

import (
	"errors"
	"fmt"
	"time"

	"nmb/internal/testbed/clock"
)

// Tool is one row of a profile's tool table. Path is set only where the record names it. Unsafe,
// set only in an edge profile, says why a found tool fails the real runner's owner and mode check
// (F-04d 4.0.6: not owned by root, group or world writable, or in a folder the service user can
// write); such a tool is found but refused (permission).
type Tool struct {
	ID      string
	Present bool
	Path    string
	Version string
	Unsafe  string
}

// Profile is one capability column.
type Profile struct {
	Name   string // profile name
	Column string // the F-04d 4.12 column
	Source string // record and section the values come from
	Init   string // procd, systemd, openrc
	Facts  map[string]string
	Tools  []Tool
	// ZoneDB is the base's zone database (F-04d 4.9.5 shape); ZoneDBKnown false when the record
	// does not determine it.
	ZoneDB      clock.ZoneDB
	ZoneDBKnown bool
	Devices     []Device
}

// Column is one column of the F-04d 4.12 table: its profile, or the reason it has none.
type Column struct {
	Name    string
	Profile string
	Reason  string
}

// Columns lists every column of F-04d 4.12 (contract at 11f8cd9).
func Columns() []Column {
	nd := "every row is nd in F-04d 4.12: no record yet, so no values are invented"
	return []Column{
		{Name: "OpenWrt x86-64 (I-01)", Profile: "openwrt-25.12-x86-64"},
		{Name: "armsr v8 (I-02)", Profile: "openwrt-25.12-armsr-v8"},
		{Name: "armsr v7 (I-03)", Profile: "openwrt-25.12-armsr-v7"},
		{Name: "x86/generic (I-04)", Profile: "openwrt-25.12-x86-generic"},
		{Name: "Pi 4 OpenWrt (I-05)", Profile: "openwrt-25.12-rpi-4"},
		{Name: "Debian 13.7 (I-06)", Profile: "debian-13"},
		{Name: "Alpine 3.24.4 (I-07)", Profile: "alpine-3.24"},
		{Name: "Fedora IoT (I-08)", Reason: nd},
		{Name: "Ubuntu (no record, O-18)", Reason: nd},
		{Name: "Fedora / RHEL (no record, O-18)", Reason: nd},
		{Name: "Rocky (no record, O-18)", Reason: nd},
	}
}

// ErrUnknownProfile is returned for a profile name that does not exist.
var ErrUnknownProfile = errors.New("fakesys: unknown profile")

// ByName returns a profile.
func ByName(name string) (Profile, error) {
	for _, p := range Profiles() {
		if p.Name == name {
			return p, nil
		}
	}
	return Profile{}, fmt.Errorf("%w %q", ErrUnknownProfile, name)
}

// Tool returns the profile's row for a tool id; an id the profile does not list is absent.
func (p Profile) Tool(id string) (Tool, bool) {
	for _, t := range p.Tools {
		if t.ID == id {
			return t, t.Present
		}
	}
	return Tool{ID: id}, false
}

// Fact returns a fact; false when the record does not determine it.
func (p Profile) Fact(key string) (string, bool) {
	v, ok := p.Facts[key]
	return v, ok
}

// Clock returns a FakeClock that answers ZoneDatabase with the profile's value. A profile whose
// record does not determine the zone database refuses: the test must say what it wants.
func (p Profile) Clock(start time.Time, loc *time.Location, opts ...clock.Option) (*clock.FakeClock, error) {
	if !p.ZoneDBKnown {
		return nil, fmt.Errorf("fakesys: profile %s: the zone database is not determined by %s", p.Name, p.Source)
	}
	return clock.New(start, loc, append([]clock.Option{clock.WithZoneDB(p.ZoneDB)}, opts...)...), nil
}

// With returns a copy of the profile with one tool row replaced (or added) and a new name: the
// edge profiles are made this way.
func (p Profile) With(name string, tool Tool) Profile {
	c := p
	c.Name = name
	c.Tools = nil
	replaced := false
	for _, t := range p.Tools {
		if t.ID == tool.ID {
			t, replaced = tool, true
		}
		c.Tools = append(c.Tools, t)
	}
	if !replaced {
		c.Tools = append(c.Tools, tool)
	}
	c.Facts = map[string]string{}
	for k, v := range p.Facts {
		c.Facts[k] = v
	}
	return c
}
