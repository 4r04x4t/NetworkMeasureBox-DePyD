//go:build !router

package fulld

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/config/settingsdoc"
	"nmb/internal/config/speedconf"
	"nmb/internal/web/api/config"
)

// The settings from the command line (package SETTINGS-ALL; owner, 2026-12-03): nmbd
// --config-list [section], --config-get key and --config-set key=value, root only, general build
// only. They use the web page's own settings area (internal/web/api/config): the same list of
// keys, states and values, the same check and the same override file in the daemon's state
// folder (written with the daemon's owner and mode, as from the page). A key the build does not
// read from that file is refused: nothing is saved that nothing reads. No value of a set is
// echoed, and a secret's value is never printed.

// ConfigOp is one of the three commands.
type ConfigOp int

// The commands.
const (
	ConfigList ConfigOp = iota
	ConfigGet
	ConfigSet
)

// Argument bounds.
const (
	maxConfigName  = 64
	maxConfigValue = 512
)

// ConfigDeps are the outside parts of the commands.
type ConfigDeps struct {
	Places Places
	UID    int // the caller's real uid: 0 only
	Clock  clock.Clock
	// testRoot lets a test's places name the test's user as root (never set outside the tests).
	testRoot bool
}

// ConfigSystem runs a command on the real machine as the calling user.
func ConfigSystem(op ConfigOp, arg string, stdout, stderr io.Writer) int {
	d := ConfigDeps{Places: System(), UID: realMachine().getuid(), Clock: clock.New(nil, nil)}
	return Config(d, op, arg, stdout, stderr)
}

// Config runs one command: exit 0 done, 1 refused (one line on stderr, a reason code), 2 a bad
// argument.
func Config(d ConfigDeps, op ConfigOp, arg string, stdout, stderr io.Writer) int {
	refuse := func(code int, reason string) int {
		_, _ = fmt.Fprintf(stderr, "config: refused: %s\n", reason)
		return code
	}
	switch {
	case d.UID < 0 || uint32(d.UID) != d.Places.RootUID || d.Places.RootUID != rootUID && !d.testRoot: // #nosec G115 -- checked not negative
		return refuse(1, "root only")
	case !d.Places.Known:
		return refuse(1, d.Places.Reason)
	}
	ws := d.Places.webSettings()
	area, err := config.New(config.Deps{Clock: d.Clock, Settings: ws, Table: speedconf.NewWebTable(ws.ws.Limits), Root: ws.src, Bot: ws.bot, Box: ws.box})
	if err != nil {
		return refuse(1, "settings_table")
	}
	switch op {
	case ConfigSet:
		return configSet(area, arg, stdout, refuse)
	case ConfigGet:
		if !nameOK(arg) {
			return refuse(2, "bad_key_name")
		}
		conf := ws.Read()
		e, ok := area.Get(&conf, arg)
		if !ok {
			return refuse(1, "unknown_key")
		}
		_, _ = io.WriteString(stdout, entryText(e))
		return 0
	}
	if arg != "" && !nameOK(arg) {
		return refuse(2, "bad_section_name")
	}
	return configList(area, ws.Read(), arg, stdout, refuse)
}

func configList(area *config.Area, conf speedconf.Settings, section string, stdout io.Writer, refuse func(int, string) int) int {
	var b strings.Builder
	last := ""
	for _, e := range area.Catalog(&conf) {
		if section != "" && e.Section != section {
			continue
		}
		if e.Section != last {
			last = e.Section
			head, _ := settingsdoc.Section(e.Section)
			fmt.Fprintf(&b, "[%s] %s\n\n", e.Section, head.Label)
		}
		b.WriteString(entryText(e))
		b.WriteString("\n")
	}
	if last == "" {
		return refuse(1, "unknown_section")
	}
	_, _ = io.WriteString(stdout, b.String())
	return 0
}

func configSet(area *config.Area, arg string, stdout io.Writer, refuse func(int, string) int) int {
	name, text, ok := strings.Cut(arg, "=")
	name = strings.TrimSpace(name)
	switch {
	case !ok || !nameOK(name):
		return refuse(2, "want key=value")
	case len(text) > maxConfigValue || strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return refuse(2, "bad_value_text")
	}
	r, err := area.SetOne(name, text)
	switch {
	case errors.Is(err, config.ErrUnknownKey):
		return refuse(1, "unknown_key")
	case errors.Is(err, config.ErrNotEditable):
		return refuse(1, "not_settable_on_this_build: "+r.Key+" (set in root's settings file only, or not read by this build)")
	case errors.Is(err, config.ErrOff):
		return refuse(1, "web_actions_off: [web] actions of root's settings file does not allow settings outside the file")
	case err != nil:
		return refuse(1, "save_failed")
	case r.Code != "":
		return refuse(1, "invalid_value: "+r.Key+": "+r.Code)
	case !r.Changed:
		_, _ = fmt.Fprintf(stdout, "config-set: %s unchanged\n", r.Key)
	case r.Bot:
		_, _ = fmt.Fprintf(stdout, "config-set: %s saved; nmb-bot restarts within a minute to apply it\n", r.Key)
	default:
		_, _ = fmt.Fprintf(stdout, "config-set: %s saved; the daemon reads it at its next speed test\n", r.Key)
	}
	return 0
}

// nameOK: a key or section name: 1-64 bytes of a-z, 0-9, '_' and '.'.
func nameOK(s string) bool {
	if s == "" || len(s) > maxConfigName {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// entryText is one key for people: name, state, type and limits, default, apply, the English
// label and help, and the value (a secret: set or not set).
func entryText(e config.Entry) string {
	var b strings.Builder
	doc, _ := settingsdoc.Key(e.Key)
	fmt.Fprintf(&b, "%s  (%s)\n  %s\n", e.Key, stateText(e.State), doc.Label)
	if doc.Help != "" {
		fmt.Fprintf(&b, "  %s\n", doc.Help)
	}
	fmt.Fprintf(&b, "  type: %s%s\n", e.Type, limitText(e))
	if e.Default != nil {
		fmt.Fprintf(&b, "  default: %s\n", quoteEmpty(*e.Default))
	} else if e.DefaultRule != "" {
		fmt.Fprintf(&b, "  default: %s\n", e.DefaultRule)
	}
	apply := "at once"
	if rest, ok := strings.CutPrefix(e.Apply, "restart:"); ok {
		apply = "after a restart of " + rest
	}
	fmt.Fprintf(&b, "  applies: %s", apply)
	if e.Confirm == "timed" {
		b.WriteString("; needs a timed confirm")
	}
	b.WriteString("\n")
	switch {
	case e.Set != nil && *e.Set:
		b.WriteString("  value: set (secret, not shown)\n")
	case e.Set != nil:
		b.WriteString("  value: not set\n")
	case e.Value != nil:
		fmt.Fprintf(&b, "  value: %s (%s)\n", quoteEmpty(*e.Value), e.Source)
	case e.Source != "":
		fmt.Fprintf(&b, "  value: unknown (%s)\n", e.Source)
	}
	return b.String()
}

func stateText(s string) string {
	switch s {
	case config.StateEditable:
		return "settable: nmbd --config-set or the web page"
	case config.StateReadOnly:
		return "read only: root sets it in the settings file"
	}
	return "not in this build"
}

func limitText(e config.Entry) string {
	var parts []string
	if e.Min != nil && e.Max != nil {
		parts = append(parts, num(*e.Min)+" to "+num(*e.Max))
	} else if e.Min != nil {
		parts = append(parts, "at least "+num(*e.Min))
	} else if e.Max != nil {
		parts = append(parts, "at most "+num(*e.Max))
	}
	if len(e.Allowed) > 0 {
		parts = append(parts, "one of "+strings.Join(e.Allowed, ", "))
	}
	if e.MaxLen > 0 {
		parts = append(parts, "at most "+strconv.Itoa(e.MaxLen)+" bytes")
	}
	if e.MaxItems > 0 {
		parts = append(parts, "at most "+strconv.Itoa(e.MaxItems)+" items")
	}
	if len(parts) == 0 {
		return ""
	}
	return ", " + strings.Join(parts, ", ")
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func quoteEmpty(s string) string {
	if s == "" {
		return `""`
	}
	return s
}
