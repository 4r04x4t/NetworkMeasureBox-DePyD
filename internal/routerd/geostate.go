package routerd

import (
	"bytes"
	"io"
	"os"
)

// geoStateMax bounds the read: the file holds five short lines.
const geoStateMax = 256

// geoNames maps the file's keys to the status record's member names, in the record's order.
var geoNames = [...]struct{ key, member string }{
	{"mode", "wifi_country_mode"},
	{"geo", "geo_country"},
	{"kernel", "reg_kernel"},
	{"effective", "reg_effective"},
}

// readGeoState reads path into status members; a missing or unreadable file gives none.
func readGeoState(path string) []kvString {
	f, err := os.Open(path) // #nosec G304 -- a fixed root-owned path, read at most geoStateMax bytes
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, geoStateMax+1))
	if err != nil || len(b) > geoStateMax {
		return nil
	}
	return parseGeoState(b)
}

// kvString is one checked member of the GeoIP state.
type kvString struct{ name, value string }

// parseGeoState keeps the known keys whose value is a country code (two capital letters) or, for
// mode, also auto or unset; everything else is left out, so the record holds codes only.
func parseGeoState(b []byte) []kvString {
	vals := map[string]string{}
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		k, v, ok := bytes.Cut(line, []byte{'='})
		if !ok {
			continue
		}
		key, val := string(k), string(v)
		if countryCode(val) || (key == "mode" && (val == "auto" || val == "unset")) {
			vals[key] = val
		}
	}
	var out []kvString
	for _, n := range geoNames {
		if v, ok := vals[n.key]; ok {
			out = append(out, kvString{n.member, v})
		}
	}
	return out
}

// countryCode reports whether s is two capital ASCII letters.
func countryCode(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}
