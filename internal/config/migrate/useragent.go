package migrate

import (
	"slices"
	"strings"
)

// The key names of the user agent rule (F-04a 3.5.8; brief 3.9).
const (
	KeyUserAgent     = "speedtest.user_agent"
	KeyUserAgentMode = "speedtest.user_agent_mode"
)

// The words of a Python user_agent_mode line and the status values of user_agent_mode_ignored
// (codes.json list config_user_agent_mode_ignored).
const (
	ModeAutoFresh   = "auto_fresh"
	ModeCustom      = "custom"
	ModePreset      = "preset"
	ModeOther       = "other"
	ModeNMBIdentity = "nmb_identity" // the bridge's own word: no warning, no status entry
)

// pythonPresets are the ten preset keys of Python's USER_AGENT_PRESETS
// (common/user_agent.py@ad3758c:17-78); Python sends each as a preset (:152-153).
func pythonPresets() []string {
	return []string{"headless_chrome_linux", "headless_chrome_arm", "chrome_windows", "chrome_linux", "chrome_mac",
		"firefox_linux", "firefox_windows", "safari_mac", "chrome_android", "nmb_native"}
}

// Origin says who wrote the file the reader read: the rule "only custom counts" is the rule of a
// Python file (F-04a 3.5.8); a native save of user_agent removes the mode line, so in a file the
// store wrote the value counts without one.
type Origin int

// The origins.
const (
	OriginPython Origin = iota + 1
	OriginNative
)

// UserAgentResult is what the store does with the two lines.
type UserAgentResult struct {
	Custom      string // the custom agent in effect; "" = the own identity
	ModeIgnored string // the value of the status field user_agent_mode_ignored; "" = none
	Issues      []string
}

// ResolveUserAgent applies the rule of F-04a 3.5.8 to the lines of a file. valid is C-05's
// useragent.ParseCustom check (the store passes it in). A custom value counts only when it is
// valid and, in a Python file, only when the mode line says custom (any case, trimmed, as Python
// read it, config.py@ad3758c:1053); in every other case the own identity is used and an ignored
// non-empty value gives user_agent_not_custom. The text is never changed here.
func ResolveUserAgent(v Values, origin Origin, valid func(string) bool) UserAgentResult {
	var r UserAgentResult
	value, _ := v.Get(KeyUserAgent)
	mode, hasMode := v.Get(KeyUserAgentMode)
	word := strings.ToLower(strings.TrimSpace(mode))
	if hasMode {
		r.ModeIgnored = modeStatus(word)
	}
	if value == "" {
		return r
	}
	counts := word == ModeCustom || (origin == OriginNative && !hasMode)
	switch {
	case !counts:
		r.Issues = append(r.Issues, CodeUserAgentNotCustom)
	case !valid(value):
		r.Issues = append(r.Issues, CodeUserAgentInvalid)
	default:
		r.Custom = value
	}
	if word == ModeNMBIdentity {
		r.Issues = nil // the bridge's own line: the value is the bridge's own identity text
	}
	return r
}

// modeStatus maps a mode word to its status value; the bridge word has none.
func modeStatus(word string) string {
	switch {
	case word == ModeNMBIdentity:
		return ""
	case word == ModeAutoFresh || word == ModeCustom:
		return word
	case slices.Contains(pythonPresets(), word):
		return ModePreset
	}
	return ModeOther
}

// UserAgentLines is the change the store adds to a native set or clear of user_agent (brief
// 3.9): in a state without a Python reader of the lines the mode line is removed (when the file
// has one); with such a reader the bridge form is written: custom plus the value, or
// nmb_identity plus the own identity text for Python.
type UserAgentLines struct {
	RemoveMode bool
	Mode       string // the mode line to write ("" = none)
	Value      string // the user_agent line to write
}

// LinesForSet returns the lines for a native set (custom != "") or clear (custom == "").
func LinesForSet(custom string, fileHasMode, pythonReader bool, ownIdentityForPython string) UserAgentLines {
	if !pythonReader {
		return UserAgentLines{RemoveMode: fileHasMode, Value: custom}
	}
	if custom != "" {
		return UserAgentLines{Mode: ModeCustom, Value: custom}
	}
	return UserAgentLines{Mode: ModeNMBIdentity, Value: ownIdentityForPython}
}
