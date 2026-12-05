//go:build !router

package nl80211

import (
	"context"
	"encoding/binary"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

const (
	cmdGetReg      = 31
	attrRegAlpha2  = 33
	attrDFSRegion  = 146
	regAlpha2Len   = 2
	dfsRegionUnset = 0
)

var dfsNames = map[uint8]string{1: "DFS-FCC", 2: "DFS-ETSI", 3: "DFS-JP"}

// Reg is the kernel's global regulatory domain ("iw reg get" first block).
type Reg struct {
	Country string // two characters as the kernel gives them ("00" world)
	DFS     string // DFS-FCC, DFS-ETSI, DFS-JP or DFS-UNSET
}

// RegDomain reads the global regulatory domain (NL80211_CMD_GET_REG, no privilege needed).
func (b *Backend) RegDomain(ctx context.Context) (Reg, error) {
	const op = "nl80211 get reg"
	body, err := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmdGetReg, genlVersion)).Done()
	if err != nil {
		return Reg{}, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: nl.CodeInternal, Reason: err.Error()}
	}
	msgs, err := b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: b.family}, Data: body})
	if err != nil {
		return Reg{}, err
	}
	r, err := decodeReg(msgs, b.family)
	if err != nil {
		return Reg{}, lost(op, err)
	}
	return r, nil
}

func decodeReg(msgs []nl.Message, family uint16) (Reg, error) {
	for _, m := range msgs {
		if m.Type != family {
			continue
		}
		attrs, err := payload(m)
		if err != nil {
			return Reg{}, err
		}
		a, ok := nl.Find(attrs, attrRegAlpha2)
		if !ok || len(a.String()) != regAlpha2Len {
			return Reg{}, ErrMalformed
		}
		r := Reg{Country: a.String(), DFS: "DFS-UNSET"}
		if d, ok := nl.Find(attrs, attrDFSRegion); ok {
			if v, err := d.Uint8(); err == nil && v != dfsRegionUnset {
				r.DFS = dfsNames[v]
			}
		}
		return r, nil
	}
	return Reg{}, ErrMalformed
}
