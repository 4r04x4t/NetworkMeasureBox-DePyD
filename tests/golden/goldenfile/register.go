package goldenfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// The review key of section 4 rule 4: per register entry, the SHA-256 of its defining fields.

// hashedFields are the fields of an entry that define the fault, in hash order after the heading.
func hashedFields() []string {
	return []string{"Area", "What went wrong", "Correct behaviour", "Package that proves it"}
}

const (
	fieldSep     = "\x1f"
	missingValue = "\x00missing"
	packageField = "Package that proves it"
)

var (
	reHeading    = regexp.MustCompile(`^### (KF-[0-9]{4})\b`)
	reAnyHeading = regexp.MustCompile(`^#{1,6} `)
	// A package id stands alone: not the end of KF-0012 or REQ-RM-1234, not followed by a digit.
	rePkgInRow = regexp.MustCompile(`\b[A-Z][0-9]?-[0-9]{2}[a-z]?\b`)
	reSpaces   = regexp.MustCompile(`[ \t]+`)
	reProposal = regexp.MustCompile(`^\| (F05-P[0-9]{1,2}) \|`)
)

// FaultEntry is one register entry as far as the review needs it.
type FaultEntry struct {
	ID string
	// Hash is the review key of section 4 rule 4.
	Hash string
	// Packages are the package ids of "Package that proves it", the first one first.
	Packages []string
	// Complete is false when one of the hashed fields is missing or repeated (T-REV-2).
	Complete bool
}

// FaultRegister is the parsed KNOWN_PYTHON_FAULTS.md.
type FaultRegister struct {
	Entries map[string]FaultEntry
	// Order keeps the ids in file order.
	Order []string
}

// ParseRegister reads the register text. Line ends are made LF first, so a CRLF copy hashes the
// same. A field value outside the characters whose NFC form is themselves is refused: the
// standard library has no Unicode normalisation, so the loader fails closed instead of hashing a
// form that another tool would normalise differently.
func ParseRegister(text string) (*FaultRegister, error) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	reg := &FaultRegister{Entries: map[string]FaultEntry{}}
	var id string
	var block []string
	flush := func() error {
		if id == "" {
			return nil
		}
		e, err := entryOf(id, block)
		if err != nil {
			return err
		}
		if _, dup := reg.Entries[id]; dup {
			return fmt.Errorf("register: %s appears twice", id)
		}
		reg.Entries[id] = e
		reg.Order = append(reg.Order, id)
		return nil
	}
	for _, line := range strings.Split(text, "\n") {
		// An entry runs to the next heading of any level: a later section is not part of it.
		if reAnyHeading.MatchString(line) {
			if err := flush(); err != nil {
				return nil, err
			}
			id, block = "", nil
		}
		if m := reHeading.FindStringSubmatch(line); m != nil {
			id, block = m[1], []string{line}
			continue
		}
		if id != "" {
			block = append(block, line)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(reg.Entries) == 0 {
		return nil, errors.New("register: no entry found")
	}
	return reg, nil
}

func entryOf(id string, block []string) (FaultEntry, error) {
	e := FaultEntry{ID: id, Complete: true}
	heading, err := normalise(strings.TrimPrefix(block[0], "### "))
	if err != nil {
		return e, fmt.Errorf("register %s heading: %w", id, err)
	}
	var b strings.Builder
	b.WriteString(id + fieldSep + "heading" + fieldSep + heading + "\n")
	for _, field := range hashedFields() {
		value, ok, err := fieldValue(block, field)
		if err != nil {
			return e, fmt.Errorf("register %s %s: %w", id, field, err)
		}
		if !ok {
			e.Complete = false
			value = missingValue
		}
		if field == packageField && ok {
			e.Packages = rePkgInRow.FindAllString(value, -1)
		}
		b.WriteString(id + fieldSep + field + fieldSep + value + "\n")
	}
	e.Hash = sha256Hex([]byte(b.String()))
	return e, nil
}

// fieldValue returns the normalised value of "- <field>: <value>"; ok is false when the field is
// missing or appears more than once.
func fieldValue(block []string, field string) (string, bool, error) {
	prefix := "- " + field + ":"
	var found []string
	for _, line := range block[1:] {
		if strings.HasPrefix(line, prefix) {
			found = append(found, strings.TrimPrefix(line, prefix))
		}
	}
	if len(found) != 1 {
		return "", false, nil
	}
	v, err := normalise(found[0])
	return v, true, err
}

// normalise collapses runs of spaces and tabs and trims; it refuses text that NFC could change.
func normalise(s string) (string, error) {
	for _, r := range s {
		if !nfcStable(r) {
			return "", fmt.Errorf("character U+%04X needs Unicode normalisation, which this checker does not do", r)
		}
	}
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " ")), nil
}

// nfcStable reports characters that are certainly unchanged by NFC and cannot combine with a
// neighbour: everything below U+0300, and above it everything except combining marks, Hangul
// jamo, the Greek extended block, a few singletons and the compatibility ideographs and
// presentation forms. Anything else fails closed.
func nfcStable(r rune) bool {
	if r < 0x300 {
		return true
	}
	if unicode.Is(unicode.M, r) {
		return false
	}
	ranges := [][2]rune{
		{0x0340, 0x0390}, {0x0958, 0x0A5F}, {0x0B5C, 0x0B5D}, {0x0F43, 0x0FB9}, {0x1100, 0x11FF},
		{0x1F00, 0x1FFF}, {0x2000, 0x2001}, {0x2126, 0x2126}, {0x212A, 0x212B}, {0x2329, 0x232A},
		{0x2ADC, 0x2ADC}, {0xA960, 0xA97F}, {0xAC00, 0xD7FF}, {0xF900, 0xFAFF}, {0xFB1D, 0xFB4F},
		{0x1D15E, 0x1D1C0}, {0x2F800, 0x2FA1F},
	}
	for _, rg := range ranges {
		if r >= rg[0] && r <= rg[1] {
			return false
		}
	}
	return true
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// EntriesNaming returns the ids of the entries whose "Package that proves it" names pkg, first or
// in its also list (section 4 rule 6 b).
func (r *FaultRegister) EntriesNaming(pkg string) []string {
	var out []string
	for _, id := range r.Order {
		if contains(r.Entries[id].Packages, pkg) {
			out = append(out, id)
		}
	}
	return out
}

// ParseProposals returns the proposal ids F05-Pnn of the brief's section 12 table.
func ParseProposals(brief string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(brief, "\n") {
		if m := reProposal.FindStringSubmatch(line); m != nil {
			out[m[1]] = true
		}
	}
	return out
}
