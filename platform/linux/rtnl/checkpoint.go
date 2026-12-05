package rtnl

import (
	"context"
	"slices"
)

// Checkpoint is the NMB-owned network state at one moment (F-04d 4.0.9, F04d-R18): routes of
// tables main and 150-159 and rules with protocol 229, and addresses with IFA_PROTO 229. It
// lives in memory only.
type Checkpoint struct {
	Routes []Route
	Rules  []Rule
	Addrs  []Addr
}

// Checkpoint reads NMB's objects now.
func (b *Backend) Checkpoint(ctx context.Context) (Checkpoint, error) {
	s, err := b.Snapshot(ctx)
	if err != nil {
		return Checkpoint{}, err
	}
	return owned(s), nil
}

func owned(s *Snapshot) Checkpoint {
	var cp Checkpoint
	for _, r := range s.Routes {
		if r.Owned() && len(r.Hops) == 0 {
			cp.Routes = append(cp.Routes, r)
		}
	}
	for _, r := range s.Rules {
		if r.Owned() {
			cp.Rules = append(cp.Rules, r)
		}
	}
	for _, a := range s.Addrs {
		if a.Proto == ProtoNMB {
			cp.Addrs = append(cp.Addrs, a)
		}
	}
	return cp
}

// Rollback brings NMB's objects back to the checkpoint: what NMB added since is removed, what
// it removed is added again. Foreign objects are never touched. The first error ends it; the
// caller reads the state again (timeout and lost mean unknown).
func (b *Backend) Rollback(ctx context.Context, cp Checkpoint) error {
	now, err := b.Checkpoint(ctx)
	if err != nil {
		return err
	}
	if err := b.rollRoutes(ctx, now.Routes, cp.Routes); err != nil {
		return err
	}
	if err := b.rollRules(ctx, now.Rules, cp.Rules); err != nil {
		return err
	}
	return b.rollAddrs(ctx, now.Addrs, cp.Addrs)
}

func (b *Backend) rollRoutes(ctx context.Context, now, want []Route) error {
	for _, r := range now {
		if !slices.ContainsFunc(want, sameRoute(r)) {
			if err := b.RouteDelete(ctx, r, false); err != nil {
				return err
			}
		}
	}
	for _, r := range want {
		if !slices.ContainsFunc(now, sameRoute(r)) {
			if err := b.RouteAdd(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *Backend) rollRules(ctx context.Context, now, want []Rule) error {
	for _, r := range now {
		if !slices.ContainsFunc(want, sameRule(r)) {
			if err := b.RuleDelete(ctx, r); err != nil {
				return err
			}
		}
	}
	for _, r := range want {
		if !slices.ContainsFunc(now, sameRule(r)) {
			if err := b.RuleAdd(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *Backend) rollAddrs(ctx context.Context, now, want []Addr) error {
	same := func(a Addr) func(Addr) bool {
		return func(x Addr) bool { return x.Link == a.Link && x.Prefix == a.Prefix }
	}
	for _, a := range now {
		if !slices.ContainsFunc(want, same(a)) {
			if err := b.AddrDel(ctx, a.Link, a.Prefix); err != nil {
				return err
			}
		}
	}
	for _, a := range want {
		if !slices.ContainsFunc(now, same(a)) {
			if err := b.AddrAdd(ctx, a.Link, a.Prefix); err != nil {
				return err
			}
		}
	}
	return nil
}
