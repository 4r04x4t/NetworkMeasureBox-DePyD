//go:build !router

package fulld

import (
	"context"
	"encoding/json"

	"nmb/internal/clock"
	"nmb/internal/netd/firewall"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/portfwd"
	"nmb/internal/web/server"
)

// Port forwarding (package GAPS item 4): the page's list is port_forwards in the daemon's state
// folder (0600); nmb-netd checks, applies and keeps what it took (firewall.forward.set). nmbd
// writes no firewall itself and gains no capability.

const (
	portfwdFile  = "port_forwards"
	portfwdBytes = 8 << 10
)

type portfwdStore struct{ p Places }

func (s portfwdStore) rule() statefile.FileRule {
	r := s.p.fileRule()
	r.MaxBytes = portfwdBytes
	return r
}

// Load is the kept list (none: empty).
func (s portfwdStore) Load() ([]portfwd.Rule, error) {
	var out []portfwd.Rule
	err := storedFiles(s).with(func(d *statefile.Dir) error {
		b, err := d.Read(portfwdFile, s.rule())
		if statefile.ReasonOf(err) == statefile.ReasonMissing {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(b, &out)
	})
	return out, err
}

// Save writes the list.
func (s portfwdStore) Save(rules []portfwd.Rule) error {
	if rules == nil {
		rules = []portfwd.Rule{}
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return storedFiles(s).with(func(d *statefile.Dir) error { return d.WriteAtomic(portfwdFile, b, s.rule()) })
}

// Remove removes the page's list (factory reset).
func (s portfwdStore) Remove() error { return storedFiles(s).Remove(portfwdFile) }

// portfwdArea registers portforward.* over nmb-netd's socket.
func (p Places) portfwdArea(dial netdsvc.Dial, clk clock.Clock) area {
	st := portfwdStore{p}
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := portfwd.New(portfwd.Deps{Load: st.Load, Save: st.Save,
			Send: func(ctx context.Context, rules []portfwd.Rule) (portfwd.Reply, error) {
				fs := make([]firewall.PortForward, 0, len(rules))
				for _, r := range rules {
					fs = append(fs, firewall.PortForward{Proto: r.Proto, Port: r.Port, To: r.To, ToPort: r.ToPort})
				}
				a, err := netdsvc.CallForward(ctx, dial, clk, netdsvc.ForwardRequest{Rules: fs})
				return portfwd.Reply{Applied: a.Applied, Code: a.Code, Index: a.Index, Active: a.Active}, err
			},
			State: func(ctx context.Context) (portfwd.State, error) {
				s, err := netdsvc.Read(ctx, dial, clk)
				if err != nil || s.Firewall == nil {
					return portfwd.State{}, err
				}
				return portfwd.State{Router: s.Firewall.Router != nil, Active: s.Firewall.PortForwards}, nil
			},
			Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
