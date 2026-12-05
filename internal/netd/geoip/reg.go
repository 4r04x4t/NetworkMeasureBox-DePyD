package geoip

import (
	"bufio"
	"bytes"
	"strings"
)

// Reg is the kernel's Wi-Fi regulatory domain ("iw reg get").
type Reg struct {
	Country string // two letters, "00" world
	Rule    string // the rest of the country line, e.g. "DFS-ETSI"
}

// Unset reports whether the kernel has no country: the world domain 00 or 99 (intersection).
func (r Reg) Unset() bool { return r.Country == "" || r.Country == "00" || r.Country == "99" }

// ParseReg reads the first "country XX: rule" line of "iw reg get" (the global domain).
func ParseReg(out []byte) Reg {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "country ")
		if !ok {
			continue
		}
		cc, rule, ok := strings.Cut(rest, ":")
		cc = strings.ToUpper(strings.TrimSpace(cc))
		if ok && (CountryOK(cc) || cc == "00" || cc == "99") {
			return Reg{Country: cc, Rule: clean(rule)}
		}
	}
	return Reg{Country: "00"}
}

// Origin says where the effective domain comes from (Python llm_bundle section 4.1).
const (
	OriginConfig = "Set via config"
	OriginGeo    = "Auto-detected via GeoIP (set when the access point starts)"
	OriginKernel = "Kernel active domain"
	OriginWorld  = "Default regulatory domain"
)

// Effective is the domain the box uses: the setting unless "auto", then the kernel's when set,
// then the GeoIP country, then the world domain.
func Effective(setting string, kernel Reg, geoCC string) (string, string) {
	if s := strings.ToUpper(strings.TrimSpace(setting)); s != "" && s != "AUTO" {
		return s, OriginConfig
	}
	switch {
	case !kernel.Unset():
		return kernel.Country, OriginKernel
	case CountryOK(geoCC):
		return geoCC, OriginGeo
	}
	return "00", OriginWorld
}
