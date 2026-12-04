//go:build !router

package nl80211

import "encoding/binary"

// The security words of BSS.Security (package WIFI-CLIENT): what the network's beacon offers,
// read from its RSN and WPA elements and its privacy bit.
const (
	SecOpen       = "open"
	SecWEP        = "wep"
	SecWPA        = "wpa"        // WPA1 only
	SecWPA2       = "wpa2"       // WPA2-Personal (PSK)
	SecWPA3       = "wpa3"       // WPA3-Personal (SAE) only
	SecWPA2WPA3   = "wpa2_wpa3"  // transition mode: PSK and SAE
	SecOWE        = "owe"        // Enhanced Open
	SecEnterprise = "enterprise" // 802.1X: the box cannot join it
)

const (
	bssCapability = 5      // u16 capability information
	capPrivacy    = 0x0010 // the network wants encryption
	ieRSN         = 48
	ieVendor      = 221
	akmDot1X      = 1
	akmPSK        = 2
	akmDot1X256   = 5
	akmPSK256     = 6
	akmSAE        = 8
	akmOWE        = 18
	akmSAEExt     = 24
	maxAKMs       = 16 // a beacon lists two or three; more is not believed
)

// akms are the RSN element's key management suites of the 00-0F-AC organisation; ok false: the
// element does not decode.
func akms(ie []byte) (out []uint8, ok bool) {
	if len(ie) < 8 { // version, group cipher, pairwise count
		return nil, false
	}
	n := int(binary.LittleEndian.Uint16(ie[6:8]))
	off := 8 + 4*n
	if n > maxAKMs || len(ie) < off+2 {
		return nil, false
	}
	m := int(binary.LittleEndian.Uint16(ie[off : off+2]))
	off += 2
	if m > maxAKMs || len(ie) < off+4*m {
		return nil, false
	}
	for i := 0; i < m; i++ {
		s := ie[off+4*i : off+4*i+4]
		if s[0] == 0x00 && s[1] == 0x0f && s[2] == 0xac {
			out = append(out, s[3])
		}
	}
	return out, true
}

// securityOf names the network's security from its elements and capability bits.
func securityOf(ies []byte, capability uint16) string {
	var rsn []byte
	wpa := false
	for len(ies) >= 2 {
		id, n := ies[0], int(ies[1])
		if len(ies) < 2+n {
			break
		}
		body := ies[2 : 2+n]
		switch {
		case id == ieRSN && rsn == nil:
			rsn = body
		case id == ieVendor && n >= 4 && body[0] == 0x00 && body[1] == 0x50 && body[2] == 0xf2 && body[3] == 1:
			wpa = true
		}
		ies = ies[2+n:]
	}
	if rsn != nil {
		if s := rsnWord(rsn); s != "" {
			return s
		}
	}
	switch {
	case wpa:
		return SecWPA
	case capability&capPrivacy != 0:
		return SecWEP
	}
	return SecOpen
}

func rsnWord(rsn []byte) string {
	list, ok := akms(rsn)
	if !ok {
		return ""
	}
	var psk, sae, owe, ent bool
	for _, a := range list {
		switch a {
		case akmPSK, akmPSK256:
			psk = true
		case akmSAE, akmSAEExt:
			sae = true
		case akmOWE:
			owe = true
		case akmDot1X, akmDot1X256:
			ent = true
		}
	}
	switch {
	case psk && sae:
		return SecWPA2WPA3
	case sae:
		return SecWPA3
	case psk:
		return SecWPA2
	case owe:
		return SecOWE
	case ent:
		return SecEnterprise
	}
	return ""
}

// Channel is the channel number of a centre frequency (2.4, 5 and 6 GHz); 0 unknown.
func Channel(mhz uint32) int {
	switch {
	case mhz == 2484:
		return 14
	case mhz >= 2412 && mhz <= 2472:
		return int(mhz-2407) / 5
	case mhz >= 5955 && mhz <= 7115:
		return int(mhz-5950) / 5
	case mhz >= 5160 && mhz <= 5885:
		return int(mhz-5000) / 5
	}
	return 0
}
