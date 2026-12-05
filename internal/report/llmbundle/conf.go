//go:build !router

package llmbundle

import (
	"context"
	"strings"

	"nmb/internal/config/ini"
	"nmb/internal/redact"
)

// The settings in the bundle (Python's _sanitize_config_text): root's file and the page's
// override, each line by line. A secret, a personal value, a chat id, an account identifier and a
// dynamic DNS name are replaced by a marker that names the kind; comments are left out (free
// text the owner wrote); every other value goes through the final scrubber with the rest of the
// file. The same personal and secret values are the scrubber's needles, so they are masked
// wherever else they appear.

// Schema classes (config/schema.Class values).
const (
	classPersonal = "personal"
	classSecret   = "secret"
)

// settingsView is the two settings files, read once.
type settingsView struct {
	root, over *ini.Doc
	rootText   string
	overText   string
	class      func(string) (string, bool)
}

func loadSettings(ctx context.Context, d Deps) (settingsView, error) {
	if d.Settings == nil {
		return settingsView{}, errNoSource
	}
	s, err := d.Settings(ctx)
	if err != nil {
		return settingsView{}, err
	}
	return settingsView{root: ini.Parse([]byte(s.Root)), over: ini.Parse([]byte(s.Override)),
		rootText: s.Root, overText: s.Override, class: s.Class}, nil
}

// value is a setting: the override's over root's; "" not set.
func (v settingsView) value(section, key string) string {
	for _, d := range []*ini.Doc{v.over, v.root} {
		if d == nil {
			continue
		}
		if o, ok := d.Get(section, key); ok {
			return strings.TrimSpace(o.Value)
		}
	}
	return ""
}

// marker is the replacement of a key's value; "" keeps the value.
func (v settingsView) marker(section, key string) string {
	k := strings.ToLower(key)
	cls, known := "", false
	if v.class != nil {
		cls, known = v.class(section + "." + k)
	}
	switch {
	case cls == classSecret || (!known && secretName(k)):
		return "[REDACTED_SECRET]"
	case strings.Contains(k, "chat_id"):
		return "[REDACTED_CHAT_ID]"
	case containsAny(k, "account_id", "circuit_id", "subscriber_id", "client_id", "customer_id"):
		return "[REDACTED_IDENTIFIER]"
	case strings.Contains(k, "domain") && containsAny(section+" "+k, "duckdns", "dyndns", "dynv6"):
		return "[REDACTED_DOMAIN]"
	case cls == classPersonal || (!known && personalName(k)):
		return "[REDACTED_PERSONAL]"
	}
	return ""
}

func containsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// secretName: a key whose name says it holds a secret (the backup's rule).
func secretName(k string) bool {
	return containsAny(k, "token", "secret", "password", "passwd", "passphrase", "key", "psk", "auth")
}

// personalName: a key whose name says it holds a personal value.
func personalName(k string) bool {
	return containsAny(k, "user", "ssid", "email", "mail", "name", "phone", "address", "city", "location", "host")
}

// sanitized is one settings text with its values masked by kind.
func (v settingsView) sanitized(text string) []string {
	var out []string
	section, masking := "", false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		t := strings.TrimSpace(line)
		if masking && t != "" && (line[0] == ' ' || line[0] == '\t') {
			continue // the next line of a masked multi-line value
		}
		masking = false
		switch {
		case t == "" || t[0] == '#' || t[0] == ';':
			continue
		case t[0] == '[' && strings.HasSuffix(t, "]"):
			section = strings.ToLower(strings.TrimSpace(t[1 : len(t)-1]))
			out = append(out, t)
			continue
		}
		k, val, ok := strings.Cut(t, "=")
		k = strings.TrimSpace(k)
		if m := v.marker(section, k); ok && strings.TrimSpace(val) != "" && m != "" {
			out, masking = append(out, k+" = "+m), true
			continue
		}
		out = append(out, flat(t))
	}
	return out
}

func writeConfig(_ context.Context, in *input) ([]string, error) {
	if in.setErr != nil {
		return nil, in.setErr
	}
	out := []string{"Root's settings file:"}
	out = append(out, fenced("ini", strings.Join(in.set.sanitized(in.set.rootText), "\n"))...)
	if strings.TrimSpace(in.set.overText) != "" {
		out = append(out, "", "Settings changed on the web page (over root's file):")
		out = append(out, fenced("ini", strings.Join(in.set.sanitized(in.set.overText), "\n"))...)
	}
	return out, nil
}

// needlesOf are the personal and secret values of both files, for the scrubber.
func needlesOf(v settingsView) redact.Needles {
	var set []redact.Setting
	for _, d := range []*ini.Doc{v.root, v.over} {
		if d == nil {
			continue
		}
		for _, section := range d.Sections() {
			for _, o := range d.Options(section) {
				set = append(set, settingOf(v, section, o))
			}
		}
	}
	return redact.SettingsNeedles(set)
}

func settingOf(v settingsView, section string, o ini.Option) redact.Setting {
	k := strings.ToLower(o.Key)
	s := redact.Setting{Key: section + "." + k, Value: strings.TrimSpace(o.Value), Class: redact.ClassPlain}
	cls, known := "", false
	if v.class != nil {
		cls, known = v.class(s.Key)
	}
	// Only the schema's classes and secret names become needles: a guessed personal name
	// ("host", "name") is masked in the file, but its value ("auto") must not mask other text.
	switch {
	case cls == classSecret || (!known && secretName(k)):
		s.Class, s.Kind = redact.ClassSecret, redact.KindSecret
	case cls == classPersonal:
		s.Class, s.Kind = redact.ClassPersonal, redact.KindPersonal
	}
	return s
}
