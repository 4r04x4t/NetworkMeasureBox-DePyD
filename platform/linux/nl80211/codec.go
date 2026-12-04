//go:build !router

// Package nl80211 reads the Wi-Fi state from the kernel's nl80211 generic netlink family (brief
// N-07a): the wireless interfaces, the link of a station (signal and bit rates) and the scan
// results the kernel already holds. It only reads: no command here changes a radio, triggers a
// scan or joins a network (the station connect is N-07's, through wpa_supplicant). None of the
// commands used needs a capability (the GET_INTERFACE, GET_STATION and GET_SCAN dumps ran as
// an unprivileged user on the Pi 4).
//
// Every reply is the kernel's datagram, decoded with platform/linux/nl's checked codec. No
// hardware address (BSSID, station MAC) leaves this package: they are not decoded at all.
package nl80211

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"

	"nmb/platform/linux/nl"
)

// nl80211 numbers (linux/nl80211.h, Linux 6.12).
const (
	familyName  = "nl80211"
	genlVersion = 1

	cmdGetWiphy     = 1
	cmdGetInterface = 5
	cmdGetStation   = 17
	cmdGetScan      = 32

	attrWiphy    = 1
	attrIfindex  = 3
	attrIfname   = 4
	attrIftype   = 5
	attrStaInfo  = 21
	attrBSS      = 47
	attrSSID     = 52
	attrWiphyFrq = 38

	staSignal    = 7
	staTxBitrate = 8
	staSignalAvg = 13
	staRxBitrate = 14
	staConnected = 16

	rateBitrate   = 1 // u16, 100 kbit/s
	rateBitrate32 = 5 // u32, 100 kbit/s

	bssFrequency = 2
	bssIEs       = 6
	bssSignalMBM = 7
	bssStatus    = 9
	bssSeenMsAgo = 10

	iftypeStation = 2
	iftypeAP      = 3
	iftypeMonitor = 6

	ieSSID   = 0
	ssidMax  = 32
	maxScans = 32 // a page shows the strongest; a crowded air does not grow the answer
)

// ErrMalformed is a reply that does not decode.
var ErrMalformed = errors.New("nl80211: malformed reply")

// Iface is one wireless interface.
type Iface struct {
	Index   int32  `json:"index"`
	Name    string `json:"name"`
	Type    string `json:"type"` // station, ap, monitor, other
	FreqMHz uint32 `json:"freq_mhz,omitempty"`
	Wiphy   uint32 `json:"-"` // the radio (Wiphys)
}

// Link is a station's link to its access point; Connected false: no access point.
type Link struct {
	Connected    bool   `json:"connected"`
	SignalDBm    int    `json:"signal_dbm,omitempty"`
	SignalAvgDBm int    `json:"signal_avg_dbm,omitempty"`
	TxKbps       uint32 `json:"tx_kbps,omitempty"`
	RxKbps       uint32 `json:"rx_kbps,omitempty"`
	ConnectedS   uint32 `json:"connected_s,omitempty"`
}

// BSS is one scan result: a network seen on the air, without its hardware address.
type BSS struct {
	SSID       string `json:"ssid"` // printable text only; "" for a hidden network
	FreqMHz    uint32 `json:"freq_mhz"`
	SignalDBm  int    `json:"signal_dbm"`
	Channel    int    `json:"channel,omitempty"`
	Security   string `json:"security"` // Sec*
	Associated bool   `json:"associated,omitempty"`
	SeenMsAgo  uint32 `json:"seen_ms_ago"`
}

func iftypeName(t uint32) string {
	switch t {
	case iftypeStation:
		return "station"
	case iftypeAP:
		return "ap"
	case iftypeMonitor:
		return "monitor"
	}
	return "other"
}

// payload returns the attributes of one message of the family.
func payload(m nl.Message) ([]nl.Attr, error) {
	if len(m.Data) < nl.GenlHeaderLen {
		return nil, ErrMalformed
	}
	a, err := nl.ParseAttrs(binary.NativeEndian, m.Data[nl.GenlHeaderLen:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	return a, nil
}

// decodeIfaces reads a GET_INTERFACE dump.
func decodeIfaces(msgs []nl.Message, family uint16) ([]Iface, error) {
	var out []Iface
	for _, m := range msgs {
		if m.Type != family {
			continue
		}
		attrs, err := payload(m)
		if err != nil {
			return nil, err
		}
		if _, ok := nl.Find(attrs, attrIfindex); !ok {
			continue // a wireless device without a network interface (a P2P device)
		}
		x, err := decodeIface(attrs)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, nil
}

func decodeIface(attrs []nl.Attr) (Iface, error) {
	var x Iface
	idx, ok := nl.Find(attrs, attrIfindex)
	if !ok {
		return x, fmt.Errorf("%w: interface without index", ErrMalformed)
	}
	v, err := idx.Uint32()
	if err != nil || v == 0 || v > 1<<31-1 {
		return x, fmt.Errorf("%w: interface index", ErrMalformed)
	}
	x.Index = int32(v) // #nosec G115 -- checked above
	if a, ok := nl.Find(attrs, attrIfname); ok {
		x.Name = printable(a.String(), 15)
	}
	x.Type = "other"
	if a, ok := nl.Find(attrs, attrIftype); ok {
		if t, err := a.Uint32(); err == nil {
			x.Type = iftypeName(t)
		}
	}
	if a, ok := nl.Find(attrs, attrWiphyFrq); ok {
		x.FreqMHz, _ = a.Uint32()
	}
	if a, ok := nl.Find(attrs, attrWiphy); ok {
		x.Wiphy, _ = a.Uint32()
	}
	return x, nil
}

// decodeStation reads a GET_STATION dump of a station interface: its one peer, the access
// point. Several peers (an access point's clients) are not a station's link: the first is used.
func decodeStation(msgs []nl.Message, family uint16) (Link, error) {
	for _, m := range msgs {
		if m.Type != family {
			continue
		}
		attrs, err := payload(m)
		if err != nil {
			return Link{}, err
		}
		info, ok := nl.Find(attrs, attrStaInfo)
		if !ok {
			continue
		}
		sub, err := info.Attrs()
		if err != nil {
			return Link{}, fmt.Errorf("%w: %v", ErrMalformed, err)
		}
		return linkOf(sub), nil
	}
	return Link{}, nil
}

func linkOf(sub []nl.Attr) Link {
	l := Link{Connected: true}
	if a, ok := nl.Find(sub, staSignal); ok {
		if v, err := a.Uint8(); err == nil {
			l.SignalDBm = int(int8(v)) // #nosec G115 -- the kernel's s8
		}
	}
	if a, ok := nl.Find(sub, staSignalAvg); ok {
		if v, err := a.Uint8(); err == nil {
			l.SignalAvgDBm = int(int8(v)) // #nosec G115 -- the kernel's s8
		}
	}
	if a, ok := nl.Find(sub, staConnected); ok {
		l.ConnectedS, _ = a.Uint32()
	}
	l.TxKbps = rateOf(sub, staTxBitrate)
	l.RxKbps = rateOf(sub, staRxBitrate)
	return l
}

// rateOf is a rate_info's bit rate in kbit/s; 0 unknown.
func rateOf(sub []nl.Attr, typ uint16) uint32 {
	a, ok := nl.Find(sub, typ)
	if !ok {
		return 0
	}
	r, err := a.Attrs()
	if err != nil {
		return 0
	}
	if b, ok := nl.Find(r, rateBitrate32); ok {
		if v, err := b.Uint32(); err == nil && v <= 1<<32/100-1 {
			return v * 100
		}
	}
	if b, ok := nl.Find(r, rateBitrate); ok {
		if v, err := b.Uint16(); err == nil {
			return uint32(v) * 100
		}
	}
	return 0
}

// decodeScan reads a GET_SCAN dump; at most maxScans results are kept.
func decodeScan(msgs []nl.Message, family uint16) ([]BSS, error) {
	var out []BSS
	for _, m := range msgs {
		if m.Type != family || len(out) >= maxScans {
			continue
		}
		attrs, err := payload(m)
		if err != nil {
			return nil, err
		}
		a, ok := nl.Find(attrs, attrBSS)
		if !ok {
			continue
		}
		sub, err := a.Attrs()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
		}
		out = append(out, bssOf(sub))
	}
	return out, nil
}

func bssOf(sub []nl.Attr) BSS {
	var b BSS
	if a, ok := nl.Find(sub, bssFrequency); ok {
		b.FreqMHz, _ = a.Uint32()
	}
	if a, ok := nl.Find(sub, bssSignalMBM); ok {
		if v, err := a.Uint32(); err == nil {
			b.SignalDBm = int(int32(v)) / 100 // #nosec G115 -- the kernel's s32 mBm
		}
	}
	if a, ok := nl.Find(sub, bssStatus); ok {
		v, err := a.Uint32()
		b.Associated = err == nil && v == 1
	}
	if a, ok := nl.Find(sub, bssSeenMsAgo); ok {
		b.SeenMsAgo, _ = a.Uint32()
	}
	var capability uint16
	if a, ok := nl.Find(sub, bssCapability); ok {
		capability, _ = a.Uint16()
	}
	var ies []byte
	if a, ok := nl.Find(sub, bssIEs); ok {
		ies = a.Data
		b.SSID = ssidOf(ies)
	}
	b.Channel = Channel(b.FreqMHz)
	b.Security = securityOf(ies, capability)
	return b
}

// ssidOf finds the SSID element in the information elements; text that is not printable
// UTF-8 is shown as "" (hidden), never as raw bytes.
func ssidOf(ies []byte) string {
	for len(ies) >= 2 {
		id, n := ies[0], int(ies[1])
		if len(ies) < 2+n {
			return ""
		}
		if id == ieSSID {
			if n > ssidMax {
				return ""
			}
			return printable(string(ies[2:2+n]), ssidMax)
		}
		ies = ies[2+n:]
	}
	return ""
}

// printable keeps s if it is valid UTF-8 of at most max bytes without control characters.
func printable(s string, max int) string {
	if len(s) > max || !utf8.ValidString(s) {
		return ""
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ""
		}
	}
	return s
}
