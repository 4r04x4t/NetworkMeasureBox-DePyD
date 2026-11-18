package keysgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// maxDepth bounds the nesting of an input file; the tables nest four levels.
const maxDepth = 16

// checkDuplicates walks the tokens of one JSON value and refuses a member name that appears
// twice in one object, also as a case variant ("TYPE" beside "type": encoding/json matches a
// struct field in any case and would keep the last one silently), and nesting deeper than
// maxDepth.
func checkDuplicates(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return walkValue(dec, 0)
}

func walkValue(dec *json.Decoder, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("nested deeper than %d levels", maxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		return walkObject(dec, depth)
	case '[':
		for dec.More() {
			if err := walkValue(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return fmt.Errorf("unexpected %v", d)
}

func walkObject(dec *json.Decoder, depth int) error {
	var seen []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := tok.(string)
		if !ok {
			return fmt.Errorf("member name %v is not a string", tok)
		}
		if slices.ContainsFunc(seen, func(s string) bool { return strings.EqualFold(s, name) }) {
			return fmt.Errorf("member %q appears twice in one object (case ignored)", name)
		}
		seen = append(seen, name)
		if err := walkValue(dec, depth+1); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	_, err := dec.Token()
	return err
}
