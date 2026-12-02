package config

import (
	"slices"
	"strconv"
)

// ruleNotSet is the rule whose keys read 0 as "not set" (keys.json desc "0 = not set";
// REQ-CL-0099, REQ-CL-0203).
const ruleNotSet = "R-ISP"

// Schema lists every active key with its type, default, class, manual entry and writers.
func (s *Store) Schema() []KeyInfo {
	var notSet []string
	for _, r := range s.opts.Table.Rules() {
		if r.ID == ruleNotSet {
			notSet = r.Keys
		}
	}
	var out []KeyInfo
	for _, k := range s.opts.Table.Keys() {
		if k.Status != "active" {
			continue
		}
		zero := false
		if f, err := strconv.ParseFloat(k.Default, 64); err == nil && f == 0 {
			zero = true
		}
		out = append(out, KeyInfo{Name: k.Name, Type: k.Type, Default: k.Default, Class: string(k.Class), Doc: k.Doc,
			Writers: slices.Clone(k.Writers), NotSet: zero && slices.Contains(notSet, k.Name)})
	}
	return out
}
