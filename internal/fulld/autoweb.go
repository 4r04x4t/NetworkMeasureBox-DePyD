//go:build !router

package fulld

import (
	"nmb/internal/config/schema"
	"nmb/internal/ooklasvc"
	"nmb/internal/routerd"
	"nmb/internal/web/api/auto"
	"nmb/internal/web/server"
)

// autoArea is the measurement automation's web area (package AUTO) over the daemon's runner;
// nothing without a runner or a settings reader.
func (p Places) autoArea() area {
	conf := autoConf{src: p.speedconfSource(), box: boxConf{p}, keys: schema.Load()}
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		if gp.Runner == nil || gp.Settings == nil {
			return nil
		}
		a, err := auto.New(auto.Deps{Clock: gp.Clock, Runner: gp.Runner, Settings: gp.Settings, Auto: conf.read,
			OoklaServers: ooklasvc.ServerList(ooklaDial)}) // nmb-ookla.service's list (no test)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
