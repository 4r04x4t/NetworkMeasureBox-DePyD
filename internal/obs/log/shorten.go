package log

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// ShortenLine re-encodes a line for a datagram of at most limit bytes (brief 3.5.5, review round
// 2 finding 7): without values and stack; when it is still too long, err and then msg are cut by
// the text rule of 3.1.9 and cut is raised by the bytes removed. The line is never cut inside the
// JSON. The result has no "\n". An input that is not a line of this package is refused.
func ShortenLine(line []byte, limit int) ([]byte, error) {
	ms, err := topMembers(bytes.TrimSuffix(line, []byte("\n")))
	if err != nil {
		return nil, err
	}
	removed := 0
	kept := ms[:0]
	for _, m := range ms {
		if m.key == "values" || m.key == "stack" {
			removed += len(m.key) + 4 + len(m.raw) // "key": and the comma
			continue
		}
		kept = append(kept, m)
	}
	ms = kept
	for _, key := range []string{"err", "msg"} {
		if over := lineLen(ms, removed) - limit; over > 0 {
			removed += cutMember(ms, key, over)
		}
	}
	return assemble(ms, removed), nil
}

type rawMember struct {
	key string
	raw []byte
}

// topMembers splits a line into its top-level members in order.
func topMembers(line []byte) ([]rawMember, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("log: not a log line")
	}
	var out []rawMember
	for dec.More() {
		t, err := dec.Token()
		k, ok := t.(string)
		if err != nil || !ok {
			return nil, errors.New("log: not a log line")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errors.New("log: not a log line")
		}
		out = append(out, rawMember{key: k, raw: raw})
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, errors.New("log: not a log line")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("log: not a log line")
	}
	return out, nil
}

// cutMember cuts the text of a string member by at least over bytes and returns the bytes
// removed.
func cutMember(ms []rawMember, key string, over int) int {
	for i := range ms {
		if ms[i].key != key || len(ms[i].raw) < 2 || ms[i].raw[0] != '"' {
			continue
		}
		enc := ms[i].raw[1 : len(ms[i].raw)-1]
		out, n := cutText(enc, max(len(enc)-over, 0))
		ms[i].raw = appendQuoted(nil, out)
		return n
	}
	return 0
}

// lineLen is the length of the assembled line, with room for the cut member.
func lineLen(ms []rawMember, removed int) int {
	return len(assemble(ms, removed+999999))
}

// assemble writes the members back; cut is the old cut plus removed.
func assemble(ms []rawMember, removed int) []byte {
	cut := int64(removed)
	b := []byte{'{'}
	first := true
	for _, m := range ms {
		if m.key == "cut" {
			if n, err := strconv.ParseInt(string(m.raw), 10, 64); err == nil {
				cut += n
			}
			continue
		}
		if !first {
			b = append(b, ',')
		}
		first = false
		b = appendQuoted(b, escapedString(m.key))
		b = append(append(b, ':'), m.raw...)
	}
	if cut > 0 {
		if !first {
			b = append(b, ',')
		}
		b = strconv.AppendInt(append(b, `"cut":`...), cut, 10)
	}
	return append(b, '}')
}
