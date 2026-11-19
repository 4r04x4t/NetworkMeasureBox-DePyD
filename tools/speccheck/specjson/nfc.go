package specjson

import (
	"sort"
	"unicode"
)

// nfcSafe reports whether s is provably in Unicode Normalization Form C, and else the byte
// offset of the first rune that makes it unprovable.
//
// Go's standard library has no normalization tables (F-04f 4.12.3; C-06 generates them later
// into spec/texts/formats/unicode.json), so this check is conservative and sound rather than
// exact: it refuses every rune that can take part in a change by NFC, which is
//
//   - every nonspacing or spacing combining mark (general categories Mn and Mc): these are the
//     runes with a canonical combining class other than 0 and the second runes of canonical
//     compositions; the variation selectors are kept, because they have class 0 and compose with
//     nothing (emoji presentation in texts and icons);
//   - the runes outside Mn and Mc that NFC changes on their own (singletons, composition
//     exclusions) or that compose with the rune before them (Hangul vowel and final jamo): the
//     table below, derived from the Unicode Character Database 15.0.0 through the unicodedata
//     module of Python 3.12 on the development PC (every code point c with NFC(c) != c, a
//     combining class other than 0, or the second place of a canonical pair that NFC composes,
//     minus Mn and Mc), see docs/briefs/F-07a-notes.md.
//
// A string with such a rune is refused even when it is in NFC (for example a base letter with a
// combining macron that has no precomposed form). Enclosing marks (Me) have class 0 and compose
// with nothing, so they pass.
func nfcSafe(s string) (int, bool) {
	for i, r := range s {
		if r < 0x0300 {
			continue
		}
		if isVariationSelector(r) {
			continue
		}
		if unicode.In(r, unicode.Mn, unicode.Mc) || inNFCTable(r) {
			return i, false
		}
	}
	return 0, true
}

func isVariationSelector(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
}

type runeRange struct{ lo, hi rune }

// nfcChanging lists the runes outside Mn and Mc that NFC changes or composes (see nfcSafe).
func nfcChanging() []runeRange {
	return []runeRange{
		{0x0374, 0x0374}, {0x037E, 0x037E}, {0x0387, 0x0387}, {0x0958, 0x095F},
		{0x09DC, 0x09DD}, {0x09DF, 0x09DF}, {0x0A33, 0x0A33}, {0x0A36, 0x0A36},
		{0x0A59, 0x0A5B}, {0x0A5E, 0x0A5E}, {0x0B5C, 0x0B5D}, {0x0F43, 0x0F43},
		{0x0F4D, 0x0F4D}, {0x0F52, 0x0F52}, {0x0F57, 0x0F57}, {0x0F5C, 0x0F5C},
		{0x0F69, 0x0F69}, {0x1161, 0x1175}, {0x11A8, 0x11C2}, {0x1F71, 0x1F71},
		{0x1F73, 0x1F73}, {0x1F75, 0x1F75}, {0x1F77, 0x1F77}, {0x1F79, 0x1F79},
		{0x1F7B, 0x1F7B}, {0x1F7D, 0x1F7D}, {0x1FBB, 0x1FBB}, {0x1FBE, 0x1FBE},
		{0x1FC9, 0x1FC9}, {0x1FCB, 0x1FCB}, {0x1FD3, 0x1FD3}, {0x1FDB, 0x1FDB},
		{0x1FE3, 0x1FE3}, {0x1FEB, 0x1FEB}, {0x1FEE, 0x1FEF}, {0x1FF9, 0x1FF9},
		{0x1FFB, 0x1FFB}, {0x1FFD, 0x1FFD}, {0x2000, 0x2001}, {0x2126, 0x2126},
		{0x212A, 0x212B}, {0x2329, 0x232A}, {0x2ADC, 0x2ADC}, {0xF900, 0xFA0D},
		{0xFA10, 0xFA10}, {0xFA12, 0xFA12}, {0xFA15, 0xFA1E}, {0xFA20, 0xFA20},
		{0xFA22, 0xFA22}, {0xFA25, 0xFA26}, {0xFA2A, 0xFA6D}, {0xFA70, 0xFAD9},
		{0xFB1D, 0xFB1D}, {0xFB1F, 0xFB1F}, {0xFB2A, 0xFB36}, {0xFB38, 0xFB3C},
		{0xFB3E, 0xFB3E}, {0xFB40, 0xFB41}, {0xFB43, 0xFB44}, {0xFB46, 0xFB4E},
		{0x1D15E, 0x1D164}, {0x1D1BB, 0x1D1C0}, {0x2F800, 0x2FA1D},
	}
}

func inNFCTable(r rune) bool {
	t := nfcChanging()
	i := sort.Search(len(t), func(i int) bool { return t[i].hi >= r })
	return i < len(t) && t[i].lo <= r
}
