package runner

import "nmb/internal/speedstore"

// The setup columns of a row (package SETUPCOL; Python nmb/common/net_setup.py capture and
// finish): the box mode as the job started, the kind and ISP path of the link the row left
// through, and setup_source "changed" when the mode differed when the row was written.

// Setup is how the box is connected; an empty member is not known (NULL).
type Setup struct {
	BoxMode    string // standalone, mode_a, mode_b
	UplinkKind string // ethernet, pppoe, wifi, usb, bridge, passthrough, lag
	ISPPath    string // direct_pppoe, direct_public, direct_cgnat, behind_router
}

// Setup source codes of a row.
const (
	setupRecorded = "recorded"
	setupChanged  = "changed"
)

// captureSetup keeps the mode of the job's start.
func (r *Runner) captureSetup(j *job) {
	if r.o.Setup == nil || j == nil {
		return
	}
	s := r.o.Setup("")
	j.setup = &s
}

// setupColumns fills the row's setup columns; a reader that knows no mode leaves them NULL.
func (r *Runner) setupColumns(j *job, row *speedstore.Row) {
	if r.o.Setup == nil || row.BoxMode != nil {
		return
	}
	link := ""
	if row.BoundIface != nil {
		link = *row.BoundIface
	}
	now := r.o.Setup(link)
	mode := now.BoxMode
	if j != nil && j.setup != nil {
		mode = j.setup.BoxMode
	}
	if mode == "" {
		return
	}
	row.BoxMode = ptr(mode)
	if now.UplinkKind != "" {
		row.UplinkKind = ptr(now.UplinkKind)
	}
	if now.ISPPath != "" {
		row.ISPPath = ptr(now.ISPPath)
	}
	src := setupRecorded
	if now.BoxMode != mode {
		src = setupChanged
	}
	row.SetupSource = ptr(src)
}
