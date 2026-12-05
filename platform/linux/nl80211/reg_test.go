//go:build !router

package nl80211

import (
	"encoding/binary"
	"testing"

	"nmb/platform/linux/nl"
)

func TestDecodeReg(t *testing.T) {
	const fam = 30
	mk := func(b *nl.Builder) nl.Message {
		body, err := b.Done()
		if err != nil {
			t.Fatal(err)
		}
		return nl.Message{Header: nl.Header{Type: fam}, Data: body}
	}
	hdr := func() *nl.Builder {
		return nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmdGetReg, genlVersion))
	}
	r, err := decodeReg([]nl.Message{mk(hdr().String(attrRegAlpha2, "HU").Uint8(attrDFSRegion, 2))}, fam)
	if err != nil || r.Country != "HU" || r.DFS != "DFS-ETSI" {
		t.Fatal(r, err)
	}
	if _, err := decodeReg([]nl.Message{mk(hdr().String(attrRegAlpha2, "HUN"))}, fam); err == nil {
		t.Fatal("three letters passed")
	}
	if _, err := decodeReg(nil, fam); err == nil {
		t.Fatal("no answer passed")
	}
}
