// Package migrate holds the rules by which the store takes over a Python nmb.conf (F-04a 3.11;
// brief C-01 3.6, 3.9-3.11, 5.1): the key aliases and the removed and compat-ignored keys, the
// user agent lines, the schedule shorthand conversion, the example placeholders of [isp], the
// zone-less time of a Python file, the uplink-trust fold and the admin password step.
//
// Every function here is pure: it gets the values the reader found and returns what the store
// does with them, with the notices it reports. Nothing here reads a file, writes one or keeps
// state; the store (C-01b) applies the results in its migration save.
package migrate

// The notice codes of codes.json (list config_notice) and the issue codes this package gives.
const (
	CodeScheduleConverted  = "schedule_converted"
	CodeShorthandRefused   = "shorthand_refused"
	CodeISPExampleValues   = "isp_example_values"
	CodeTimeZoneUnknown    = "time_zone_unknown"
	CodeTrustFoldFull      = "trust_fold_full"
	CodeUserAgentNotCustom = "user_agent_not_custom"
	CodeUserAgentInvalid   = "user_agent_invalid"
	CodeGeneratedMissing   = "generated_missing"
	CodeBootCopyINIIgnored = "boot_copy_ini_ignored"
	paramTrue              = "true"
	pythonReadAsSeconds    = "seconds"
)

// Notice is one entry of the status member notices (brief 3.4, O-F04-189): a code, the key it is
// about (or "") and plain parameters. It never holds a value of class personal or secret.
type Notice struct {
	Code   string
	Key    string
	Params map[string]string
}

// Values are the raw texts the reader found, by "<section>.<key>", trimmed as the reader trims
// them (F-04a 3.2.3). A key that is not in the file is not in the map.
type Values map[string]string

// Get returns the text of a key and whether the file has it.
func (v Values) Get(name string) (string, bool) {
	s, ok := v[name]
	return s, ok
}
