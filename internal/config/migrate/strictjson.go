package migrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// maxJSONDepth bounds the nesting of an answer; the trust answer nests three levels.
const maxJSONDepth = 8

// trustMembers are the member names of netd's answer and of its network entries.
func trustMembers() []string { return []string{"state_id", "networks", "id", "marked_ts"} }

// exactMembers walks the tokens of one JSON value and refuses a member name that is not one of
// names exactly, a name seen twice in one object, and nesting deeper than maxJSONDepth.
func exactMembers(data []byte, names []string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return walkJSON(dec, names, 0)
}

func walkJSON(dec *json.Decoder, names []string, depth int) error {
	if depth > maxJSONDepth {
		return fmt.Errorf("nested deeper than %d levels", maxJSONDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		return walkMembers(dec, names, depth)
	case json.Delim('['):
		for dec.More() {
			if err := walkJSON(dec, names, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}

func walkMembers(dec *json.Decoder, names []string, depth int) error {
	var seen []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := tok.(string)
		if !slices.Contains(names, name) || slices.Contains(seen, name) {
			return fmt.Errorf("member %q is unknown or appears twice", name)
		}
		seen = append(seen, name)
		if err := walkJSON(dec, names, depth+1); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}
