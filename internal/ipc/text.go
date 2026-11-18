package ipc

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"
)

// Text is a text argument that crosses IPC unchanged (O-F04-354): the text as a JSON string
// when it is UTF-8 and its escaped form fits the frame, else text_b64, standard base64 of the
// raw bytes (F-04c 3.10.1, config.import). Exactly one member is set.
type Text struct {
	Text *string `json:"text,omitempty"`
	B64  *string `json:"text_b64,omitempty"`
}

// TextArg chooses the member for b in a frame of at most maxFrame bytes: text_b64 when b is not
// UTF-8 or when JSON escaping would push the frame over its limit (a 1 MiB text of '"' escapes to
// 2 MiB; as base64 it is 1.34 MiB and fits 1,536 KiB). The envelope reserve of 1 KiB stands for
// the rest of the frame. A text that fits in neither form is refused.
func TextArg(b []byte, maxFrame int) (Text, error) {
	room := maxFrame - EnvelopeReserve
	if utf8.Valid(b) {
		s := string(b)
		if enc, err := Marshal(s); err == nil && len(enc) <= room {
			return Text{Text: &s}, nil
		}
	}
	if base64.StdEncoding.EncodedLen(len(b))+2 > room {
		return Text{}, NewError(CodeInvalid, "the text does not fit the frame in either form").WithReason(ReasonFrameLimit)
	}
	s := base64.StdEncoding.EncodeToString(b)
	return Text{B64: &s}, nil
}

// Bytes is the receiving half (C-01, P-06): the raw bytes of either form, at most maxBytes
// decoded; text_b64 in exactly the standard form (padding, no line breaks). Whether the bytes
// are UTF-8 is the receiver's check after decoding.
func (t Text) Bytes(maxBytes int) ([]byte, error) {
	switch {
	case t.Text != nil && t.B64 == nil:
		if len(*t.Text) > maxBytes {
			return nil, errors.New("ipc: text over its limit")
		}
		return []byte(*t.Text), nil
	case t.B64 != nil && t.Text == nil:
		if base64.StdEncoding.DecodedLen(len(*t.B64)) > maxBytes+2 {
			return nil, errors.New("ipc: text over its limit")
		}
		if strings.ContainsAny(*t.B64, "\r\n") { // the decoder skips line breaks; the form has none
			return nil, errors.New("ipc: text_b64 is not standard base64 within its limit")
		}
		b, err := base64.StdEncoding.Strict().DecodeString(*t.B64)
		if err != nil || len(b) > maxBytes {
			return nil, errors.New("ipc: text_b64 is not standard base64 within its limit")
		}
		return b, nil
	}
	return nil, errors.New("ipc: exactly one of text and text_b64")
}
