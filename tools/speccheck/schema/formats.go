package schema

import "strings"

// Format checks a string against the grammar of one named type (x-format). The grammars are code
// (F-04e 5.1: "implemented in code by each code base, with vectors"); spec/types.json gives each
// named type its JSON type and bounds.
type Format func(string) bool

// formats are the named types this checker implements. A named type of spec/types.json that a
// value is checked against and that has no row here is a finding (value_format), never a pass;
// the package that adds a named type the spec files themselves use adds its row here with its
// vectors.
func formats() map[string]Format {
	return map[string]Format{
		"member_name": isMemberName,
	}
}

// isMemberName is the grammar F-04.md 1.4 proposes for member_name,
// [A-Za-z_][A-Za-z0-9_.-]{0,63}, with one optional leading '$': the member names of a meta-schema
// include $schema in every file, and those of the schema meta-schema $defs and $ref (an open
// format question for spec/types.json, see docs/briefs/F-07a-notes.md). At most 64 bytes.
func isMemberName(s string) bool {
	if len(s) > 64 {
		return false
	}
	s = strings.TrimPrefix(s, "$")
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		if letter || (i > 0 && (c == '.' || c == '-' || (c >= '0' && c <= '9'))) {
			continue
		}
		return false
	}
	return true
}
