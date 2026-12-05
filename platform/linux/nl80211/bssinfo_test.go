//go:build !router

package nl80211

import (
	"testing"

	"nmb/platform/linux/nl"
)

// rsn is an RSN element with the given 00-0F-AC key management suites.
func rsn(akm ...byte) []byte {
	b := []byte{1, 0, 0x00, 0x0f, 0xac, 4, 1, 0, 0x00, 0x0f, 0xac, 4, byte(len(akm)), 0} // #nosec G115 -- small test values; a Linux uid fits uint32
	for _, a := range akm {
		b = append(b, 0x00, 0x0f, 0xac, a)
	}
	return append([]byte{ieRSN, byte(len(b))}, b...) // #nosec G115 -- small test values; a Linux uid fits uint32
}

func TestSecurityOf(t *testing.T) {
	wpa1 := []byte{ieVendor, 4, 0x00, 0x50, 0xf2, 1}
	cases := []struct {
		ies  []byte
		cap  uint16
		want string
	}{
		{nil, 0, SecOpen},
		{nil, capPrivacy, SecWEP},
		{wpa1, capPrivacy, SecWPA},
		{rsn(akmPSK), capPrivacy, SecWPA2},
		{rsn(akmPSK256), capPrivacy, SecWPA2},
		{rsn(akmSAE), capPrivacy, SecWPA3},
		{rsn(akmPSK, akmSAE), capPrivacy, SecWPA2WPA3},
		{rsn(akmOWE), capPrivacy, SecOWE},
		{rsn(akmDot1X), capPrivacy, SecEnterprise},
		{append(rsn(akmPSK), wpa1...), capPrivacy, SecWPA2},
		{[]byte{ieRSN, 3, 1, 0, 0}, capPrivacy, SecWEP},                    // a cut RSN element is not believed
		{[]byte{ieRSN, 8, 1, 0, 0, 0x0f, 0xac, 4, 0xff, 0xff}, 0, SecOpen}, // a huge count is refused
		{[]byte{ieRSN, 40}, capPrivacy, SecWEP},                            // an element longer than the list
	}
	for i, c := range cases {
		if got := securityOf(c.ies, c.cap); got != c.want {
			t.Errorf("case %d: %q, want %q", i, got, c.want)
		}
	}
}

func TestChannel(t *testing.T) {
	for mhz, ch := range map[uint32]int{2412: 1, 2472: 13, 2484: 14, 5180: 36, 5825: 165, 5955: 1, 6115: 33, 900: 0, 0: 0} {
		if got := Channel(mhz); got != ch {
			t.Errorf("%d MHz: %d, want %d", mhz, got, ch)
		}
	}
}

func typesNest(b *nl.Builder, typ uint16, types ...uint16) {
	b.Nest(typ, func(t *nl.Builder) {
		for _, x := range types {
			t.Bytes(x, nil)
		}
	})
}

// limit is one limit of a combination: its most interfaces, then its types.
func limit(ls *nl.Builder, idx uint16, l []uint16) {
	ls.Nest(idx, func(x *nl.Builder) { x.Uint32(limitMax, uint32(l[0])); typesNest(x, limitTypes, l[1:]...) })
}

// comb is one interface combination: limits of (max, types), the most interfaces and channels.
func comb(b *nl.Builder, idx uint16, maxNum, channels uint32, limits ...[]uint16) {
	b.Nest(idx, func(c *nl.Builder) {
		c.Nest(combLimits, func(ls *nl.Builder) {
			for i, l := range limits {
				limit(ls, uint16(i+1), l)
			}
		})
		c.Uint32(combMaxNum, maxNum).Uint32(combNumChannels, channels)
	})
}

func TestDecodeWiphys(t *testing.T) {
	// Radio 0 in two parts of a split dump: bands, then types and an AP+STA combination on one
	// channel. Radio 1: a station and an AP, but only one interface at a time.
	msgs := []nl.Message{
		msg(t, 3, func(b *nl.Builder) {
			b.Uint32(attrWiphy, 0).Nest(attrWiphyBands, func(x *nl.Builder) { x.Bytes(0, nil).Bytes(1, nil) })
		}),
		msg(t, 3, func(b *nl.Builder) {
			b.Uint32(attrWiphy, 0)
			typesNest(b, attrSupportedTypes, iftypeStation, iftypeAP)
			b.Nest(attrCombinations, func(x *nl.Builder) {
				comb(x, 1, 2, 1, []uint16{1, iftypeStation}, []uint16{1, iftypeAP})
			})
		}),
		msg(t, 3, func(b *nl.Builder) {
			b.Uint32(attrWiphy, 1).Nest(attrWiphyBands, func(x *nl.Builder) { x.Bytes(3, nil) })
			typesNest(b, attrSupportedTypes, iftypeStation, iftypeAP)
			b.Nest(attrCombinations, func(x *nl.Builder) {
				comb(x, 1, 1, 1, []uint16{1, iftypeStation, iftypeAP})
				comb(x, 2, 2, 2, []uint16{1, iftypeStation, iftypeAP}) // one slot only
			})
		}),
	}
	got, err := decodeWiphys(msgs, fam)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	r0, r1 := got[0], got[1]
	if len(r0.Bands) != 2 || r0.Bands[0] != "2.4ghz" || r0.Bands[1] != "5ghz" || !r0.Station || !r0.AP || !r0.APAndSTA || !r0.SameChannel {
		t.Fatalf("radio 0: %+v", r0)
	}
	if len(r1.Bands) != 1 || r1.Bands[0] != "6ghz" || r1.APAndSTA {
		t.Fatalf("radio 1: %+v", r1)
	}
	checkWiphyCombinations(t)
}

// checkWiphyCombinations: two slots of either type on two channels are AP and station, not on one
// channel; a broken combination list is refused.
func checkWiphyCombinations(t *testing.T) {
	t.Helper()
	either := []nl.Message{msg(t, 3, func(b *nl.Builder) {
		b.Uint32(attrWiphy, 2).Nest(attrCombinations, func(x *nl.Builder) {
			comb(x, 1, 2, 2, []uint16{2, iftypeStation, iftypeAP})
		})
	})}
	if got, err := decodeWiphys(either, fam); err != nil || !got[0].APAndSTA || got[0].SameChannel {
		t.Fatalf("two slots of either type, two channels: %+v %v", got, err)
	}
	bad := msg(t, 3, func(b *nl.Builder) { b.Uint32(attrWiphy, 0).Bytes(attrCombinations, []byte{9}) })
	if _, err := decodeWiphys([]nl.Message{bad}, fam); err == nil {
		t.Fatal("a broken combination list is refused")
	}
}

func FuzzSecurityOf(f *testing.F) {
	f.Add(rsn(akmPSK, akmSAE), uint16(capPrivacy))
	f.Fuzz(func(t *testing.T, ies []byte, capability uint16) { _ = securityOf(ies, capability) })
}

func FuzzDecodeWiphys(f *testing.F) {
	f.Add([]byte{4, 0, 1, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = decodeWiphys([]nl.Message{{Header: nl.Header{Type: fam}, Data: append([]byte{3, 1, 0, 0}, data...)}}, fam)
	})
}
