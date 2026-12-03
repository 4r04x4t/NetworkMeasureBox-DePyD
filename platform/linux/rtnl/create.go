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
var createKinds = map[string]bool{"wireguard": true}

// LinkCreate makes a link of kind with name and NMB's alias ("nmb:<role>"), down. An existing
// name is the error exists (NLM_F_EXCL): nothing of someone else's is taken over. The kernel
// takes the alias only on a change of an existing link, so it is set right after; when that
// fails the new link is deleted again.
func (b *Backend) LinkCreate(ctx context.Context, kind, name, alias string) error {
	const op = "link create"
	if !createKinds[kind] || name == "" || !validName(name) || !strings.HasPrefix(alias, "nmb:") || len(alias) > 64 {
		return invalid(op, "kind, name or alias")
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(unix.AF_UNSPEC, 0, 0, 0)).
		String(iflaIfname, name).
		Nest(iflaLinkinfo, func(i *nl.Builder) { i.String(iflaInfoKind, kind) }).Done()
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
