package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"nmb/internal/ipc"
	"nmb/internal/statefile/strictjson"
)

// detailsDepth is the nesting of a details member's value inside the record.
const detailsDepth = 2

// maxTextBytes is how long a text value of details may stay when the record has to be cut: brief
// 3.1.9's values rule cuts a Str value longer than 2 KiB first, as a text field, so that one long
// value does not drop all the members after it (brief 3.11.3; review round 2, contract 4).
const maxTextBytes = 2 << 10

// encodedMember is one details member, encoded once: its "name": and its value.
type encodedMember struct {
	name  []byte // "name":
	value []byte
}

func (m encodedMember) size() int { return len(m.name) + len(m.value) }

// encodeMembers checks and encodes the details members once.
func encodeMembers(members []Member) ([]encodedMember, error) {
	if len(members) > MaxMembers {
		return nil, errors.New("status: more than 512 details members")
	}
	seen := map[string]bool{}
	out := make([]encodedMember, 0, len(members))
	for _, m := range members {
		if !memberName(m.Name) || seen[m.Name] {
			return nil, fmt.Errorf("status: details member name %q is not a name or is given twice", m.Name)
		}
		seen[m.Name] = true
		v, err := ipc.Marshal(m.Value)
		if err != nil {
			return nil, fmt.Errorf("status: details member %q cannot be encoded: %w", m.Name, err)
		}
		// What a reader refuses is refused here, so the record never turns unknown at its
		// readers without an error at the publisher (an integer outside ±(2^53 − 1), F-04c 3.1
		// point 5; nesting past the record's limit: the record and details are two levels).
		if err := strictjson.Check(v, strictjson.DefaultDepth-detailsDepth); err != nil {
			return nil, fmt.Errorf("status: details member %q is not what a reader takes: %w", m.Name, err)
		}
		out = append(out, encodedMember{name: []byte(`"` + m.Name + `":`), value: v})
	}
	return out, nil
}

// details joins the first n members into an object.
func details(members []encodedMember, n int) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(members[i].name)
		b.Write(members[i].value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// encodeRecord encodes rec with its details, cut when the record would pass MaxRecordBytes by
// the values rule of brief 3.1.9 (brief 3.11.3): first every text value over 2 KiB is cut as a
// text field (cutText), then members are dropped whole from the last back until the record fits;
// details_cut says that either happened. A record that fits is never cut.
func encodeRecord(rec Record, members []encodedMember) ([]byte, error) {
	rec.Details = details(members, len(members))
	rec.DetailsCut = false
	b, err := ipc.Marshal(rec)
	if err != nil || len(b) <= MaxRecordBytes {
		return b, err
	}
	members = cutTexts(members)
	rec.DetailsCut = true
	rec.Details = json.RawMessage(`{}`)
	empty, err := ipc.Marshal(rec)
	if err != nil {
		return nil, err
	}
	room := MaxRecordBytes - len(empty)
	n := 0
	for used := 0; n < len(members); n++ {
		add := members[n].size()
		if n > 0 {
			add++
		}
		if used+add > room {
			break
		}
		used += add
	}
	rec.Details = details(members, n)
	b, err = ipc.Marshal(rec)
	if err == nil && len(b) > MaxRecordBytes {
		return nil, errors.New("status: the record does not fit 63 KiB even without details")
	}
	return b, err
}

// cutTexts returns the members with every text value over maxTextBytes cut (a copy; the
// snapshot keeps its members).
func cutTexts(members []encodedMember) []encodedMember {
	out := make([]encodedMember, len(members))
	for i, m := range members {
		out[i] = m
		if len(m.value) > 0 && m.value[0] == '"' && len(m.value)-2 > maxTextBytes {
			out[i].value = cutText(m.value)
		}
	}
	return out
}

// cutText cuts an encoded JSON string as a text field of brief 3.1.9: the encoded bytes between
// the quotes are cut at a character boundary, never inside an escape, and the marker
// "…[cut <n> bytes]" is appended, n being the encoded bytes removed; the marker counts toward the
// 2 KiB. q is a string as ipc.Marshal writes it (valid UTF-8, escapes of two or six bytes).
func cutText(q []byte) []byte {
	content := q[1 : len(q)-1]
	room := maxTextBytes - len(cutMarker(len(content))) // the marker is never longer than this one
	keep := 0
	for keep < len(content) {
		step := tokenLen(content[keep:])
		if keep+step > room {
			break
		}
		keep += step
	}
	out := make([]byte, 0, maxTextBytes+2)
	out = append(out, '"')
	out = append(out, content[:keep]...)
	out = append(out, cutMarker(len(content)-keep)...)
	return append(out, '"')
}

// tokenLen is the length of the escape or the UTF-8 character at the start of s.
func tokenLen(s []byte) int {
	if s[0] == '\\' {
		if len(s) > 1 && s[1] == 'u' {
			return min(6, len(s))
		}
		return min(2, len(s))
	}
	_, n := utf8.DecodeRune(s)
	return n
}

// cutMarker is the field-level marker of brief 3.1.9.
func cutMarker(n int) string { return "…[cut " + strconv.Itoa(n) + " bytes]" }
