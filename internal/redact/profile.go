package redact

// Profile is one of the four surfaces of brief 4.7: a closed set, so a caller cannot build a
// weaker mix by mistake.
type Profile uint8

// The profiles of brief 4.7.
const (
	ProfileLog Profile = iota + 1
	ProfileSupport
	ProfileLLM
	ProfileSelftest
	profileEnd
)

// treatment is what a profile does with a kind (one cell of the table of 4.7).
type treatment uint8

const (
	keep treatment = iota
	mask
	pseudonym
)

// Valid reports whether p is one of the four profiles.
func (p Profile) Valid() bool { return p >= ProfileLog && p < profileEnd }

// String is the profile's name of brief 4.7.
func (p Profile) String() string {
	switch p {
	case ProfileLog:
		return "log"
	case ProfileSupport:
		return "support"
	case ProfileLLM:
		return "llm"
	case ProfileSelftest:
		return "selftest"
	}
	return ""
}

// ParseProfile returns the profile of a name of brief 4.7.
func ParseProfile(name string) (Profile, bool) {
	for p := ProfileLog; p < profileEnd; p++ {
		if p.String() == name {
			return p, true
		}
	}
	return 0, false
}

// treats is the table of brief 4.7, the one source of what each profile masks: the kinds secret,
// chat, circuit, ddns, personal, email and long are masked everywhere; the last four columns are
// written out here.
func (p Profile) treats(k Kind) treatment {
	switch k {
	case KindMAC:
		return p.cell(keep, keep, pseudonym, keep)
	case KindSite:
		return p.cell(keep, keep, mask, keep)
	case KindPublicIP:
		return p.cell(keep, keep, mask, mask)
	case KindTailnet:
		return p.cell(keep, mask, mask, keep)
	}
	return mask
}

// cell picks the column of the table by profile: log, support, llm, selftest.
func (p Profile) cell(log, support, llm, selftest treatment) treatment {
	switch p {
	case ProfileLog:
		return log
	case ProfileSupport:
		return support
	case ProfileLLM:
		return llm
	}
	return selftest
}

// Masks reports whether the profile masks values of the kind (mask or pseudonym).
func (p Profile) Masks(k Kind) bool { return p.treats(k) != keep }
