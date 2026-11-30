package value

import (
	"encoding/json"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/config/schema"
)

// isoCountries are the assigned ISO 3166-1 alpha-2 codes (tzdata iso3166.tab, 249 codes): the
// build-time list of country codes a regulatory database can know (REQ-CL-0027, REQ-CL-0109).
// A code outside it (ZZ, a user-assigned code) is refused with not_allowed and the key keeps
// its default; whether the box's own database has an assigned code is N-07's run-time check.
const isoCountries = "AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT " +
	"BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH " +
	"ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT " +
	"HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS " +
	"LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI " +
	"NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG " +
	"SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG " +
	"UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW"

// knownCountry reports whether an upper-case code is an assigned ISO 3166-1 alpha-2 code.
func knownCountry(code string) bool {
	return len(code) == 2 && slices.Contains(strings.Fields(isoCountries), code)
}

// The element grammar of json:pf_rules (F-04a 3.5, [port_forward] rules; port_forward.py@ad3758c
// clean_rule): at most 64 objects {name, proto, ext, ip, port, on}.
const (
	pfMaxRules = 64
	pfMaxRange = 1000
)

var pfName = regexp.MustCompile(`^[A-Za-z0-9 .:+\-_]{1,32}$`)

// pfRule is one element in its written member order.
type pfRule struct {
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Ext   string `json:"ext"`
	IP    string `json:"ip"`
	Port  int    `json:"port"`
	On    bool   `json:"on"`
}

// checkPFRules keeps the elements that pass and reports one type issue when any is left out
// (O-F04-160: kept in the file, reported, left out of the value).
func checkPFRules(_ schema.Key, s string) Result {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil || len(raw) > pfMaxRules {
		return fail(CodeType)
	}
	kept := make([]pfRule, 0, len(raw))
	for _, r := range raw {
		if e, ok := pfElement(r); ok {
			kept = append(kept, e)
		}
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return fail(CodeType)
	}
	res := good(string(b))
	if len(kept) != len(raw) {
		res.Problems = []Problem{{Code: CodeType}}
	}
	return res
}

// pfElement parses and checks one element strictly.
func pfElement(r json.RawMessage) (pfRule, bool) {
	var e pfRule
	dec := json.NewDecoder(strings.NewReader(string(r)))
	dec.DisallowUnknownFields()
	if dec.Decode(&e) != nil || !pfName.MatchString(e.Name) || !slices.Contains([]string{"tcp", "udp", "both"}, e.Proto) {
		return pfRule{}, false
	}
	lo, hi, ok := pfPorts(e.Ext)
	if !ok || hi-lo >= pfMaxRange || e.Port < 0 || e.Port > 65535 {
		return pfRule{}, false
	}
	if a, err := netip.ParseAddr(e.IP); err != nil || !a.Is4() {
		return pfRule{}, false
	}
	return e, true
}

// pfPorts reads "a" or "a-b" with 1 <= a <= b <= 65535.
func pfPorts(s string) (int, int, bool) {
	a, b, isRange := strings.Cut(s, "-")
	lo, err1 := strconv.Atoi(a)
	hi := lo
	var err2 error
	if isRange {
		hi, err2 = strconv.Atoi(b)
	}
	if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi || strings.Trim(s, "0123456789-") != "" {
		return 0, 0, false
	}
	return lo, hi, true
}
