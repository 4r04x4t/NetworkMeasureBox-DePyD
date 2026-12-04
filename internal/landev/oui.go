//go:build !router

// Package landev is the LAN device list of the general build (package G2): the kernel's
// neighbour table on the LAN links, joined with nmb-netd's DHCP lease names and a vendor from the
// bundled IEEE MA-L table, and an optional bounded scan that only touches the LAN's own subnets.
package landev

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
)

// ouiTable is the IEEE Registration Authority's public MA-L listing (oui.txt, retrieved
// 2026-12-04), reduced by tools/ouigen to "HHHHHH<TAB>name" lines and gzip-compressed. See
// README.oui in this folder for its origin and terms.
//
//go:embed oui.txt.gz
var ouiTable []byte

// Vendor names that are not from the table (data, never shown untranslated by the GUI).
const (
	VendorRandom = "~random" // a locally administered address (a phone's private address, a VM)
	maxOUIRows   = 1 << 17
)

// OUI looks a vendor up by the first three bytes of an address; the table is read once.
type OUI struct {
	once   sync.Once
	keys   []uint32
	names  []string
	err    error
	source []byte
}

// NewOUI makes the lookup over a compressed table (nil: the bundled one).
func NewOUI(table []byte) *OUI {
	if table == nil {
		table = ouiTable
	}
	return &OUI{source: table}
}

// Vendor is the name for mac, VendorRandom for a locally administered address, "" when unknown.
func (o *OUI) Vendor(mac [6]byte) string {
	if mac[0]&0x02 != 0 {
		return VendorRandom
	}
	o.once.Do(o.load)
	if o.err != nil {
		return ""
	}
	k := uint32(mac[0])<<16 | uint32(mac[1])<<8 | uint32(mac[2])
	i := sort.Search(len(o.keys), func(i int) bool { return o.keys[i] >= k })
	if i < len(o.keys) && o.keys[i] == k {
		return o.names[i]
	}
	return ""
}

// Err is the table's load error (nil before the first lookup or when it loaded).
func (o *OUI) Err() error { o.once.Do(o.load); return o.err }

func (o *OUI) load() {
	o.keys, o.names, o.err = parseOUI(o.source)
	o.source = nil
}

// parseOUI reads the compressed table; rows must be sorted, unique and well formed.
func parseOUI(table []byte) ([]uint32, []string, error) {
	z, err := gzip.NewReader(bytes.NewReader(table))
	if err != nil {
		return nil, nil, err
	}
	var keys []uint32
	var names []string
	sc := bufio.NewScanner(z)
	for sc.Scan() {
		k, name, err := ouiRow(sc.Text())
		if err != nil {
			return nil, nil, err
		}
		if len(keys) > 0 && k <= keys[len(keys)-1] || len(keys) >= maxOUIRows {
			return nil, nil, errors.New("oui: rows out of order or too many")
		}
		keys, names = append(keys, k), append(names, name)
	}
	return keys, names, sc.Err()
}

func ouiRow(line string) (uint32, string, error) {
	h, name, ok := strings.Cut(line, "\t")
	b, err := hex.DecodeString(h)
	if !ok || err != nil || len(b) != 3 || name == "" || len(name) > 64 {
		return 0, "", errors.New("oui: malformed row")
	}
	return uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2]), name, nil
}
