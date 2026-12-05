// Package dossier makes the SLA dossier (brief R-03, part R-03b): one self-contained HTML file
// of the box's own measurements of a window, with the charts of internal/report/chart inline,
// built from the stored data only by R-01's figures. It carries no script and no outside
// resource; every value is escaped by html/template at output, exactly once.
package dossier

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The report namespace catalogue (brief R-03 B9): one flat JSON file per language, key to text,
// like the web UI's web/general/i18n. Every key is in every language (TestCatalogue).
//
//go:embed i18n/*.json
var catalogueFS embed.FS

// Langs are the languages of the build, the web UI's ids.
var Langs = []string{"en", "hu", "de", "fr", "uk", "ro", "it", "es", "pt", "pt_br", "zh"}

// decimalComma are the languages whose numbers take a decimal comma.
var decimalComma = map[string]bool{"hu": true, "de": true, "fr": true, "uk": true, "ro": true, "it": true,
	"es": true, "pt": true, "pt_br": true}

// Catalogue is every language's texts.
type Catalogue map[string]map[string]string

// LoadCatalogue reads the embedded files; a language missing a key of en is an error.
func LoadCatalogue() (Catalogue, error) {
	c := Catalogue{}
	for _, l := range Langs {
		raw, err := catalogueFS.ReadFile("i18n/" + l + ".json")
		if err != nil {
			return nil, fmt.Errorf("dossier: %s: %w", l, err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("dossier: %s: %w", l, err)
		}
		c[l] = m
	}
	var missing []string
	for _, l := range Langs {
		for k := range c["en"] {
			if c[l][k] == "" {
				missing = append(missing, l+":"+k)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("dossier: missing texts %s", strings.Join(missing, ", "))
	}
	return c, nil
}

// Known reports whether lang is a language of the build.
func Known(lang string) bool {
	for _, l := range Langs {
		if l == lang {
			return true
		}
	}
	return false
}

// text is a language's text of key with its {name} placeholders filled; an unknown key is the
// key itself (a build fault the catalogue test catches).
func (c Catalogue) text(lang, key string, args ...string) string {
	s, ok := c[lang][key]
	if !ok {
		return key
	}
	for i := 0; i+1 < len(args); i += 2 {
		s = strings.ReplaceAll(s, "{"+args[i]+"}", args[i+1])
	}
	return s
}
