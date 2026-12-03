//go:build router

package routerd

// outageStarted is the end of startOutage; the router build hands the list to no one
// (outageweb.go is the general build's).
func (dm *daemon) outageStarted(*outageWatch) { dm.outageLog() }

// outageHook is empty on the router: no hand-off.
type outageHook struct{}
