//go:build router

package routerd

// The router build has no outage hand-off (outageweb.go is the general build's).
type outageHook struct{}

func (*daemon) handOutages(*outageWatch) {}
