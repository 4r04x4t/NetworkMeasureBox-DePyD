package dossier

import (
	"time"

	"nmb/internal/export"
	"nmb/internal/probe/outage"
	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Target is one ping target as stored.
type Target struct {
	ID      int64
	Addr    string
	Label   string
	Gateway bool
}

// Data are the stored rows of one window and the facts of the box, as the caller read them
// (read-only; brief R-03 4.1: never measured, never written).
type Data struct {
	Start, End int64          // the window, wall ms; 1 h <= End-Start <= MaxWindow
	Zone       *time.Location // the box's zone; nil is UTC
	Generated  int64          // wall ms
	BoxID      string
	Version    string
	Provider   string // [isp] name as entered; "" not set
	Contract   statuscode.Contract
	IsLocal    statuscode.IsLocal
	Targets    []Target
	Minutes    []export.PingMinute // oldest first; the same rows as the ping CSV
	Outages    []outage.Row
	Speed      []speedstore.Row
	// KeyFingerprint is the fingerprint of the key the caller signs the rendered bytes with
	// (sign.Signer.Fingerprint); "" when the file will not be signed (brief 4.13, B4).
	KeyFingerprint string
	// CSV: the links to the data files of the same window (the web route's; false offline).
	CSV CSVLinks
}

// CSVLinks are the addresses of the window's CSV files ("" none).
type CSVLinks struct{ Ping, Speed, Outages, SpeedDetailed, Events string }

// Window bounds (brief 4.15): 1 h to 120 d.
const (
	MinWindow = int64(time.Hour / time.Millisecond)
	MaxWindow = 120 * 24 * MinWindow
)

// MaxMinuteRows bounds the minute table inside the HTML (the CSV holds them all; brief Q2 is
// open, so a longer table says where the rest is).
const MaxMinuteRows = 50_000
