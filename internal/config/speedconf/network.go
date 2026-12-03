//go:build !router

package speedconf

import (
	"bytes"
	"io"
)

// SectionValues reads the given keys of one section of root's file in one read (nmb-netd's
// [network] keys, package N-03 part 4): a key that is absent is not in the map. A file that
// cannot be read is a code; a missing file is an empty map (every key then has its default).
func SectionValues(src Source, section string, keys []string) (map[string]string, string) {
	out := map[string]string{}
	f, state, _ := openConf(src)
	switch {
	case state == StateMissing:
		return out, ""
	case f == nil || state != StateOK:
		return nil, TrustedUnreadable
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes))
	if err != nil {
		return nil, TrustedUnreadable
	}
	for _, k := range keys {
		v, found, code := scanKey(bytes.NewReader(b), section, k)
		if code != "" {
			return nil, code
		}
		if found {
			out[k] = v
		}
	}
	return out, ""
}
