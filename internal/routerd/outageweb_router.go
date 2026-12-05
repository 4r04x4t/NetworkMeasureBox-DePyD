//go:build router

package routerd

import (
	"nmb/internal/clock"
	"nmb/internal/status"
)

// outageStarted is the end of startOutage; the router build hands the list to no one
// (outageweb.go is the general build's).
func (dm *daemon) outageStarted(*outageWatch) { dm.outageLog() }

// outageHook is empty on the router: no hand-off.
type outageHook struct{}

// startMeasureFed is startMeasure; the router build hands the status feed to no one
// (outageweb.go is the general build's).
func (dm *daemon) startMeasureFed(cfg *ProbeConfig) { dm.startMeasure(cfg) }

// The general web server's hooks (webgeneral.go) do nothing on the router.
func (dm *daemon) startGeneral(WebDeps) bool       { return false }
func (dm *daemon) generalTick()                    {}
func (dm *daemon) stopGeneral(clock.Mono)          {}
func (dm *daemon) generalMembers() []status.Member { return nil }
func (dm *daemon) webLoginMember() []status.Member { return nil }
