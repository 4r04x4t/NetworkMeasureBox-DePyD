//go:build !router

package cloudflare

// coloCities is the city and country of the Cloudflare data centres near the boxes and of the
// large ones (package SRVLOC): the public IATA code of the edge, never the client's place.
//
//nmb:allow-long one line per code group
var coloCities = map[string]string{
	"AMS": "Amsterdam, NL", "ARN": "Stockholm, SE", "ATH": "Athens, GR", "BCN": "Barcelona, ES", "BEG": "Belgrade, RS",
	"BER": "Berlin, DE", "BRU": "Brussels, BE", "BTS": "Bratislava, SK", "BUD": "Budapest, HU", "CDG": "Paris, FR",
	"CPH": "Copenhagen, DK", "DUB": "Dublin, IE", "DUS": "Düsseldorf, DE", "EDI": "Edinburgh, GB", "FCO": "Rome, IT",
	"FRA": "Frankfurt, DE", "GVA": "Geneva, CH", "HAM": "Hamburg, DE", "HEL": "Helsinki, FI", "IST": "Istanbul, TR",
	"KBP": "Kyiv, UA", "KIV": "Chisinau, MD", "LHR": "London, GB", "LIS": "Lisbon, PT", "LJU": "Ljubljana, SI",
	"LUX": "Luxembourg, LU", "MAD": "Madrid, ES", "MAN": "Manchester, GB", "MRS": "Marseille, FR", "MUC": "Munich, DE",
	"MXP": "Milan, IT", "OSL": "Oslo, NO", "OTP": "Bucharest, RO", "PRG": "Prague, CZ", "RIX": "Riga, LV",
	"SJJ": "Sarajevo, BA", "SKP": "Skopje, MK", "SOF": "Sofia, BG", "TLL": "Tallinn, EE", "TLV": "Tel Aviv, IL",
	"VIE": "Vienna, AT", "VNO": "Vilnius, LT", "WAW": "Warsaw, PL", "ZAG": "Zagreb, HR", "ZRH": "Zurich, CH",
	"ATL": "Atlanta, US", "BOS": "Boston, US", "DEN": "Denver, US", "DFW": "Dallas, US", "EWR": "Newark, US",
	"IAD": "Ashburn, US", "LAX": "Los Angeles, US", "MIA": "Miami, US", "ORD": "Chicago, US", "PHX": "Phoenix, US",
	"SEA": "Seattle, US", "SJC": "San Jose, US", "YVR": "Vancouver, CA", "YYZ": "Toronto, CA", "GRU": "Sao Paulo, BR",
	"BOM": "Mumbai, IN", "DXB": "Dubai, AE", "HKG": "Hong Kong, HK", "JNB": "Johannesburg, ZA", "NRT": "Tokyo, JP",
	"SIN": "Singapore, SG", "SYD": "Sydney, AU",
}

// coloLocation is server_location of an edge: "<city>, <country> (<code>)", or "Cloudflare
// <code>" for a code the table does not know.
func coloLocation(colo string) string {
	if city, ok := coloCities[colo]; ok {
		return city + " (" + colo + ")"
	}
	return "Cloudflare " + colo
}
