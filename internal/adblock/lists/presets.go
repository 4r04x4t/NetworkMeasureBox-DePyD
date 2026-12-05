//go:build !router

package lists

// Preset is a list the owner may enable, with its terms (brief N-12 7.1, N12-R13). NMB never
// ships or redistributes a list: the box downloads it for the owner's own use.
type Preset struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Licence string `json:"licence"` // SPDX id, or "none_stated"
	Terms   string `json:"terms"`   // a code the surfaces translate: attribution, non_commercial, none_stated
}

// Presets are the four lists Python offered, with the terms the brief found (7.1). None is
// enabled until the owner enables it.
var Presets = []Preset{
	{ID: "adaway", Name: "AdAway", URL: "https://adaway.org/hosts.txt", Licence: "CC-BY-3.0", Terms: "attribution"},
	{ID: "stevenblack", Name: "StevenBlack unified hosts", URL: "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts",
		Licence: "MIT", Terms: "non_commercial"},
	{ID: "yoyo", Name: "Peter Lowe's ad server list", URL: "https://pgl.yoyo.org/adservers/serverlist.php?hostformat=hosts&showintro=0&mimetype=plaintext",
		Licence: "none_stated", Terms: "none_stated"},
	{ID: "someonewhocares", Name: "Dan Pollock's hosts file", URL: "https://someonewhocares.org/hosts/zero/hosts", Licence: "none_stated",
		Terms: "non_commercial"},
}

// PresetByID finds a preset.
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}
