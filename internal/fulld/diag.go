//go:build !router

package fulld

import (
	"context"
	"slices"

	"nmb/internal/clock"
	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
	"nmb/internal/redact"
	"nmb/internal/web/api/backup"
)

// The diagnostics' settings and services (package SMALLGAPS b). The settings are root's file and
// the page's override as keys and values: every secret key is cut by the backup's Redact (schema
// class secret, or a name that says it is one) and only named; the values left are scrubbed once
// more with the log profile (addresses, URLs with credentials, key shapes), and comments are
// dropped (free text).

// diagSettings is one settings file for the diagnostics.
type diagSettings struct {
	Values   map[string]string `json:"values"`
	Redacted []string          `json:"redacted"`
	Error    string            `json:"error,omitempty"`
}

// settingsDiag reads both files now.
func (p Places) settingsDiag(keys *schema.Table) func(context.Context) any {
	ws, src := p.webSettings(), p.speedconfSource()
	return func(context.Context) any {
		out := map[string]diagSettings{}
		for name, read := range map[string]func() (string, error){
			"root":     func() (string, error) { return rootText(src) },
			"override": func() (string, error) { return overrideText(ws) },
		} {
			text, err := read()
			if err != nil {
				out[name] = diagSettings{Values: map[string]string{}, Redacted: []string{}, Error: "unreadable"}
				continue
			}
			out[name] = settingsValues(text, keys)
		}
		return out
	}
}

// settingsValues cuts the secrets of an INI text and gives its "section.key" values.
func settingsValues(text string, keys *schema.Table) diagSettings {
	cut, redacted := backup.Redact(text, keys)
	d := diagSettings{Values: map[string]string{}, Redacted: redacted}
	if d.Redacted == nil {
		d.Redacted = []string{}
	}
	scrub := redact.NewLive(redact.ProfileLog, nil)
	if scrub.Rebuild(nil) != nil {
		return diagSettings{Values: map[string]string{}, Redacted: d.Redacted, Error: "no_scrubber"}
	}
	doc := ini.Parse([]byte(cut))
	for _, section := range doc.Sections() {
		for _, o := range doc.Options(section) {
			name := section + "." + o.Key
			if !slices.Contains(d.Redacted, name) {
				d.Values[name] = string(scrub.Scrub(nil, []byte(o.Value)))
			}
		}
	}
	return d
}

// servicesDiag is each service's state, as the "This box" card checks it.
func (p Places) servicesDiag(clk clock.Clock) func(context.Context) any {
	checks := p.productServices(clk)
	return func(ctx context.Context) any {
		out := make(map[string]string, len(checks))
		for _, c := range checks {
			out[c.name] = c.state(ctx)
			if c.last != nil {
				if l := c.last(); l != "" {
					out[c.name] += " (" + l + ")"
				}
			}
		}
		return out
	}
}
