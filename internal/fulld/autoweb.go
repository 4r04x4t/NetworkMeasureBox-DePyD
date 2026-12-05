//go:build !router

package fulld

import (
	"errors"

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
			OoklaServers: ooklasvc.ServerList(ooklaDial), // nmb-ookla.service's list (no test)
			Failover:     p.foWeb(), Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// foWeb is the failover state as the automation area sees it.
type foWeb struct{ f *ooklaFO }

func (w foWeb) Fallback() ([]uint32, bool) {
	c := w.f.Conf()
	return c.IDs, c.Auto
}

func (w foWeb) SetFallback(ids []uint32, on bool) error {
	c := FoConf{IDs: ids, Auto: on}
	if !ValidFoConf(c) {
		return errors.New("fulld: fallback list refused")
	}
	return w.f.SetConf(c)
}

func (w foWeb) Health() []auto.Health {
	out := []auto.Health{}
	for _, h := range w.f.Health() {
		out = append(out, auto.Health{ID: h.ID, State: h.State(), LastOKMs: h.LastOKMs, LastFailMs: h.LastFailMs, Fails: h.Fails})
	}
	return out
}

func (w foWeb) Gone() uint32 { return w.f.Gone() }

// foWeb is the daemon's failover state for the page (a state of its own when none was made).
func (p Places) foWeb() auto.Failover {
	if p.fo == nil {
		return foWeb{newFailover(p.stateOpener(), nil)}
	}
	return foWeb{p.fo}
}
