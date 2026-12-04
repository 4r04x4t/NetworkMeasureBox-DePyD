//go:build !router

package rtnl

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// LinkSetAlias gives an existing link of one of kinds NMB's alias ("nmb:<role>"). It is for a link a
// program NMB runs made itself (OpenVPN's tun link, brief N-14 4.2), whose name was free before
// the program started; a link that already has an alias, or of another kind, is refused.
func (b *Backend) LinkSetAlias(ctx context.Context, name string, kinds []string, alias string) error {
	const op = "link set alias"
	if name == "" || !validName(name) || len(kinds) == 0 || !strings.HasPrefix(alias, "nmb:") || len(alias) > 64 {
		return invalid(op, "name, kind or alias")
	}
	l, err := b.LinkByName(ctx, name)
	if err != nil {
		return err
	}
	if !slices.Contains(kinds, l.Kind) || (l.Alias != "" && l.Alias != alias) {
		return invalid(op, "foreign link")
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(unix.AF_UNSPEC, l.Index, 0, 0)).String(iflaIfalias, alias).Done()
	return b.do(ctx, op, unix.RTM_NEWLINK, 0, body, err)
}
