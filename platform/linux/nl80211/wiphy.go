//go:build !router

package nl80211

import (
	"context"
	"encoding/binary"
	"fmt"
	"sort"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

// Radio is one radio's (wiphy's) capabilities (package WIFI-CLIENT): its bands, whether it can
// be a station and an access point, and whether it can be both at once (an interface
// combination with a station and an access point side by side).
type Radio struct {
	Wiphy       uint32   `json:"-"`
	Bands       []string `json:"bands"` // 2.4ghz, 5ghz, 6ghz, 60ghz
	Station     bool     `json:"station"`
	AP          bool     `json:"ap"`
	APAndSTA    bool     `json:"ap_and_station"`
	SameChannel bool     `json:"same_channel,omitempty"` // AP+STA only on one channel
}

const (
	attrWiphyBands     = 22
	attrSupportedTypes = 32
	attrCombinations   = 120
	attrSplitDump      = 174
	combLimits         = 1
	combMaxNum         = 2
	combNumChannels    = 4
	limitMax           = 1
	limitTypes         = 2
	maxRadios          = 8
)

var bandNames = map[uint16]string{0: "2.4ghz", 1: "5ghz", 2: "60ghz", 3: "6ghz"}

// Wiphys reads every radio's capabilities (a split GET_WIPHY dump, merged per radio).
func (b *Backend) Wiphys(ctx context.Context) ([]Radio, error) {
	const op = "nl80211 get wiphy"
	body, err := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmdGetWiphy, genlVersion)).Bytes(attrSplitDump, nil).Done()
	if err != nil {
		return nil, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: nl.CodeInternal, Reason: err.Error()}
	}
	msgs, err := b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: b.family, Flags: nl.FlagDump}, Data: body})
	if err != nil {
		return nil, err
	}
	r, err := decodeWiphys(msgs, b.family)
	if err != nil {
		return nil, lost(op, err)
	}
	return r, nil
}

// radioAcc gathers one radio's parts of a split dump.
type radioAcc struct {
	bands map[string]bool
	r     Radio
}

func decodeWiphys(msgs []nl.Message, family uint16) ([]Radio, error) {
	acc := map[uint32]*radioAcc{}
	for _, m := range msgs {
		if m.Type != family {
			continue
		}
		attrs, err := payload(m)
		if err != nil {
			return nil, err
		}
		w, ok := nl.Find(attrs, attrWiphy)
		if !ok {
			continue
		}
		idx, err := w.Uint32()
		if err != nil {
			return nil, fmt.Errorf("%w: wiphy index", ErrMalformed)
		}
		a := acc[idx]
		if a == nil {
			if len(acc) >= maxRadios {
				continue
			}
			a = &radioAcc{bands: map[string]bool{}, r: Radio{Wiphy: idx}}
			acc[idx] = a
		}
		if err := a.add(attrs); err != nil {
			return nil, err
		}
	}
	out := make([]Radio, 0, len(acc))
	for _, a := range acc {
		for _, name := range []string{"2.4ghz", "5ghz", "6ghz", "60ghz"} {
			if a.bands[name] {
				a.r.Bands = append(a.r.Bands, name)
			}
		}
		out = append(out, a.r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Wiphy < out[j].Wiphy })
	return out, nil
}

func (a *radioAcc) add(attrs []nl.Attr) error {
	if x, ok := nl.Find(attrs, attrWiphyBands); ok {
		sub, err := x.Attrs()
		if err != nil {
			return fmt.Errorf("%w: bands", ErrMalformed)
		}
		for _, band := range sub {
			if name, ok := bandNames[band.Type]; ok {
				a.bands[name] = true
			}
		}
	}
	if x, ok := nl.Find(attrs, attrSupportedTypes); ok {
		types, err := typeSet(x)
		if err != nil {
			return err
		}
		a.r.Station = a.r.Station || types[iftypeStation]
		a.r.AP = a.r.AP || types[iftypeAP]
	}
	if x, ok := nl.Find(attrs, attrCombinations); ok {
		return a.addCombinations(x)
	}
	return nil
}

// addCombinations notes whether any interface combination allows a station and an access point
// at once, preferring one that allows two channels.
func (a *radioAcc) addCombinations(x nl.Attr) error {
	combs, err := x.Attrs()
	if err != nil {
		return fmt.Errorf("%w: combinations", ErrMalformed)
	}
	for _, cb := range combs {
		both, oneChannel, err := apAndStation(cb)
		if err != nil {
			return err
		}
		if both && (!a.r.APAndSTA || a.r.SameChannel) {
			a.r.APAndSTA, a.r.SameChannel = true, oneChannel
		}
	}
	return nil
}

// typeSet is a nested set of interface type flags.
func typeSet(x nl.Attr) (map[uint16]bool, error) {
	sub, err := x.Attrs()
	if err != nil {
		return nil, fmt.Errorf("%w: interface types", ErrMalformed)
	}
	out := map[uint16]bool{}
	for _, t := range sub {
		out[t.Type] = true
	}
	return out, nil
}

// apAndStation says whether one interface combination allows a station and an access point at
// once, and whether they must share one channel.
func apAndStation(cb nl.Attr) (both, oneChannel bool, err error) {
	sub, err := cb.Attrs()
	if err != nil {
		return false, false, fmt.Errorf("%w: combination", ErrMalformed)
	}
	maxNum, channels := uint32(0), uint32(1)
	if x, ok := nl.Find(sub, combMaxNum); ok {
		maxNum, _ = x.Uint32()
	}
	if x, ok := nl.Find(sub, combNumChannels); ok {
		channels, _ = x.Uint32()
	}
	x, ok := nl.Find(sub, combLimits)
	if !ok || maxNum < 2 {
		return false, false, nil
	}
	limits, err := x.Attrs()
	if err != nil {
		return false, false, fmt.Errorf("%w: limits", ErrMalformed)
	}
	both, err = limitsAllowBoth(limits)
	return both, channels <= 1, err
}

// limitsAllowBoth adds up the limits' slots (station only, access point only, either) and says
// whether a station and an access point fit at once.
func limitsAllowBoth(limits []nl.Attr) (bool, error) {
	var st, ap, either uint32
	for _, l := range limits {
		n, types, err := limitOf(l)
		if err != nil {
			return false, err
		}
		n = min(n, 8)
		switch {
		case types[iftypeStation] && types[iftypeAP]:
			either += n
		case types[iftypeStation]:
			st += n
		case types[iftypeAP]:
			ap += n
		}
	}
	return (st >= 1 && ap+either >= 1) || (ap >= 1 && either >= 1) || either >= 2, nil
}

// limitOf is one limit's count and interface types.
func limitOf(l nl.Attr) (uint32, map[uint16]bool, error) {
	ls, err := l.Attrs()
	if err != nil {
		return 0, nil, fmt.Errorf("%w: limit", ErrMalformed)
	}
	n := uint32(0)
	if m, ok := nl.Find(ls, limitMax); ok {
		n, _ = m.Uint32()
	}
	t, ok := nl.Find(ls, limitTypes)
	if !ok {
		return 0, map[uint16]bool{}, nil
	}
	types, err := typeSet(t)
	return n, types, err
}
