//go:build !router

package terms

import "nmb/internal/web/server"

// RTRDeps are the RTR card's parts; the zero value is a build without the RTR card.
type RTRDeps struct{}

// RTRView is the RTR card's record.
type RTRView struct{}

func (RTRDeps) check() error              { return nil }
func (a *Area) rtrRoutes() []server.Route { return nil }
func (a *Area) rtrView() *RTRView         { return nil }
