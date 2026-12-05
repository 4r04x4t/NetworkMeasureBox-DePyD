//go:build !router

package rtnl

import (
	"context"
	"strings"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// createKinds are the link kinds LinkCreate makes (brief N-13 13.1: the contract had none for
// WireGuard; only what a caller uses is listed).
var createKinds = map[string]bool{"wireguard": true, "bridge": true, "bond": true}

// LinkCreate makes a link of kind with name and NMB's alias ("nmb:<role>"), down. An existing
// name is the error exists (NLM_F_EXCL): nothing of someone else's is taken over. The kernel
// takes the alias only on a change of an existing link, so it is set right after; when that
// fails the new link is deleted again.
func (b *Backend) LinkCreate(ctx context.Context, kind, name, alias string) error {
	return b.linkCreate(ctx, kind, name, alias, nil)
}

// BondParams are a bond's settings (linux/if_link.h IFLA_BOND_*; package GAPS-6 item 7): Mode
// 0 balance-rr, 1 active-backup, 2 balance-xor, 4 802.3ad, 5 balance-tlb, 6 balance-alb; Hash
// 0 layer2, 1 layer3+4, 2 layer2+3; LACPFast for 802.3ad. MII monitoring runs every 100 ms.
type BondParams struct {
	Mode, Hash uint8
	LACPFast   bool
}

// IFLA_BOND_* attributes (linux/if_link.h) and IFLA_INFO_DATA.
const (
	iflaInfoData       = 2
	iflaBondMode       = 1
	iflaBondMiimon     = 3
	iflaBondXmitHash   = 14
	iflaBondADLACPRate = 21
	bondMiimonMs       = 100
	bondModeMax        = 6
	bondHashMax        = 2
	bondModeBroadcast  = 3 // never made: it sends every frame on every port
	bondMode8023ad     = 4
	bondModeBalanceXor = 2
	bondModeBalanceTLB = 5
)

// LinkCreateBond makes a bond with p (LinkCreate's rules).
func (b *Backend) LinkCreateBond(ctx context.Context, name, alias string, p BondParams) error {
	if p.Mode > bondModeMax || p.Mode == bondModeBroadcast || p.Hash > bondHashMax {
		return invalid("link create", "bond parameters")
	}
	return b.linkCreate(ctx, "bond", name, alias, func(d *nl.Builder) {
		d.Uint8(iflaBondMode, p.Mode).Uint32(iflaBondMiimon, bondMiimonMs)
		switch p.Mode {
		case bondMode8023ad, bondModeBalanceXor, bondModeBalanceTLB:
			d.Uint8(iflaBondXmitHash, p.Hash)
		}
		if p.Mode == bondMode8023ad {
			rate := uint8(0)
			if p.LACPFast {
				rate = 1
			}
			d.Uint8(iflaBondADLACPRate, rate)
		}
	})
}

// LinkSetMaster puts link index into master's bridge or bond (master 0: out of any). The link
// must be NMB's own master's member to be (the caller's rule); a bond takes a member only while
// it is down.
func (b *Backend) LinkSetMaster(ctx context.Context, index, master int32) error {
	if index <= 0 || master < 0 {
		return invalid("link set master", "link index")
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(unix.AF_UNSPEC, index, 0, 0)).Uint32(iflaMaster, uint32(master)).Done() // #nosec G115 -- not negative
	return b.do(ctx, "link set master", unix.RTM_NEWLINK, 0, body, err)
}

func (b *Backend) linkCreate(ctx context.Context, kind, name, alias string, data func(*nl.Builder)) error {
	const op = "link create"
	if !createKinds[kind] || name == "" || !validName(name) || !strings.HasPrefix(alias, "nmb:") || len(alias) > 64 {
		return invalid(op, "kind, name or alias")
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(unix.AF_UNSPEC, 0, 0, 0)).
		String(iflaIfname, name).
		Nest(iflaLinkinfo, func(i *nl.Builder) {
			i.String(iflaInfoKind, kind)
			if data != nil {
				i.Nest(iflaInfoData, data)
			}
		}).Done()
	if err := b.do(ctx, op, unix.RTM_NEWLINK, nl.FlagCreate|nl.FlagExcl, body, err); err != nil {
		return err
	}
	l, err := b.LinkByName(ctx, name)
	if err != nil {
		return err
	}
	body, err = nl.NewBuilder(order).Raw(ifinfo(unix.AF_UNSPEC, l.Index, 0, 0)).String(iflaIfalias, alias).Done()
	if err := b.do(ctx, "link set alias", unix.RTM_NEWLINK, 0, body, err); err != nil {
		_ = b.do(ctx, "link delete", unix.RTM_DELLINK, 0, ifinfo(unix.AF_UNSPEC, l.Index, 0, 0), nil)
		return err
	}
	return nil
}

// LinkByName finds a link; not_found when there is none.
func (b *Backend) LinkByName(ctx context.Context, name string) (Link, error) {
	links, err := b.Links(ctx)
	if err != nil {
		return Link{}, err
	}
	for _, l := range links {
		if l.Name == name {
			return l, nil
		}
	}
	return Link{}, &notFound{name: name}
}

// LinkDeleteOwned deletes the link index only when it is NMB's (its alias) and of kind; a
// foreign link is refused and left alone (KF-0019).
func (b *Backend) LinkDeleteOwned(ctx context.Context, index int32, kind string) error {
	const op = "link delete"
	l, err := b.Link(ctx, index)
	if err != nil {
		return err
	}
	if !l.Owned() || l.Kind != kind {
		return invalid(op, "not NMB's link of kind "+kind)
	}
	return b.do(ctx, op, unix.RTM_DELLINK, 0, ifinfo(unix.AF_UNSPEC, index, 0, 0), nil)
}

type notFound struct{ name string }

func (e *notFound) Error() string { return "link " + e.name + " not found" }

// IsNotFound reports LinkByName's error for a missing link.
func IsNotFound(err error) bool {
	_, ok := err.(*notFound)
	return ok
}
