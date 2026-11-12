package goldenfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// strictUnmarshal decodes into a typed value with numbers kept as json.Number and unknown keys
// refused.
func strictUnmarshal(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

// decodeStrict maps a tree into a typed value and requires that the value encodes back to the
// same tree. So no unknown key, no key in another letter case (encoding/json matches those), no
// empty optional field and no missing required field passes unnoticed.
func decodeStrict(tree any, out any) error {
	canon, err := CanonicalLine(tree)
	if err != nil {
		return err
	}
	if err := strictUnmarshal(canon, out); err != nil {
		return err
	}
	back, err := ToTree(out)
	if err != nil {
		return err
	}
	if p := firstDiff(tree, back, ""); p != "" {
		return fmt.Errorf("not in the case schema at %s (unknown, misspelled, empty optional or missing required field)", p)
	}
	return nil
}

// firstDiff returns the path of the first place where two trees differ, or "".
func firstDiff(a, b any, path string) string {
	switch at := a.(type) {
	case map[string]any:
		bt, ok := b.(map[string]any)
		if !ok {
			return orRoot(path)
		}
		return firstObjectDiff(at, bt, path)
	case []any:
		bt, ok := b.([]any)
		if !ok || len(at) != len(bt) {
			return orRoot(path)
		}
		for i := range at {
			if p := firstDiff(at[i], bt[i], fmt.Sprintf("%s[%d]", path, i)); p != "" {
				return p
			}
		}
		return ""
	}
	if a != b {
		return orRoot(path)
	}
	return ""
}

func firstObjectDiff(a, b map[string]any, path string) string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		av, aok := a[k]
		bv, bok := b[k]
		if aok != bok {
			return path + "." + k
		}
		if p := firstDiff(av, bv, path+"."+k); p != "" {
			return p
		}
	}
	return ""
}

func orRoot(path string) string {
	if path == "" {
		return "(top level)"
	}
	return path
}

// ParseCase decodes a case file strictly and checks its canonical form: the bytes must be exactly
// the canonical encoding of what they hold (T-CASE-2). Rules that need the groups table, the
// register or the input folder are checked by (*Suite).Validate.
func ParseCase(data []byte) (*Case, error) {
	tree, err := ParseTree(data)
	if err != nil {
		return nil, err
	}
	canon, err := Canonical(tree)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canon, data) {
		return nil, fmt.Errorf("goldenfile: not in canonical form (keys sorted, two-space indent, final newline); first difference at byte %d", firstByteDiff(canon, data))
	}
	var c Case
	if err := decodeStrict(tree, &c); err != nil {
		return nil, fmt.Errorf("goldenfile: %w", err)
	}
	if err := c.checkForm(); err != nil {
		return nil, fmt.Errorf("goldenfile: case %q: %w", c.ID, err)
	}
	return &c, nil
}

// ParseInput decodes one differential input file (an input object of 5.1), strictly; its form
// need not be canonical, but its fields are checked as a case's input.
func ParseInput(data []byte) (*RawInput, error) {
	tree, err := ParseTree(data)
	if err != nil {
		return nil, err
	}
	var in RawInput
	if err := decodeStrict(tree, &in); err != nil {
		return nil, fmt.Errorf("goldenfile: input: %w", err)
	}
	if err := in.checkForm(); err != nil {
		return nil, fmt.Errorf("goldenfile: input: %w", err)
	}
	return &in, nil
}

func firstByteDiff(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// EncodeCase writes a case in its canonical file form.
func EncodeCase(c *Case) ([]byte, error) {
	tree, err := ToTree(c)
	if err != nil {
		return nil, err
	}
	return Canonical(tree)
}

// PythonSHA256 is the hash a reviewer writes into review.python_sha256: the SHA-256 of the
// canonical compact JSON of the python field (section 4 rule 7).
func PythonSHA256(p *Python) (string, error) {
	return canonicalSHA256(p)
}

// ReferenceSHA256 is the hash a reviewer writes into review.python_sha256 for a case: of its
// python field, or, for an exchange case, of its recording (the canonical compact JSON of
// input.frames), which is the Python side of an exchange (5.1, 5.5). ok is false when the case
// has neither (a case not captured yet).
func ReferenceSHA256(c *Case) (sum string, ok bool, err error) {
	if c.Input.Kind == KindExchange {
		sum, err = canonicalSHA256(c.Input.Frames)
		return sum, true, err
	}
	if c.Python == nil {
		return "", false, nil
	}
	sum, err = PythonSHA256(c.Python)
	return sum, true, err
}

func canonicalSHA256(v any) (string, error) {
	tree, err := ToTree(v)
	if err != nil {
		return "", err
	}
	line, err := CanonicalLine(tree)
	if err != nil {
		return "", err
	}
	return sha256Hex(line), nil
}
