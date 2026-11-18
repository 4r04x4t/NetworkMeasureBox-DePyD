package ipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"

	"nmb/internal/statefile/strictjson"
)

// wireRequest has pointer members so that a missing member is told from a zero value.
type wireRequest struct {
	V    *int            `json:"v"`
	ID   json.RawMessage `json:"id"`
	Verb *string         `json:"verb"`
	Args json.RawMessage `json:"args"`
}

// decodeRequest reads one request frame strictly: one strict JSON object (strictjson) with
// exactly the members v (1), id (an integer from 1 to 2^53 − 1), verb (a verb code) and args (an
// object), matched by their exact names (a member "VERB" is unknown, never the verb). The id is
// returned also when another member is wrong, so the answer can carry it; nothing of the frame
// is echoed in the error.
func decodeRequest(line []byte) (requestFrame, *Error) {
	body := bytes.TrimSuffix(line, []byte("\n"))
	var w wireRequest
	err := strictjson.Decode(body, &w, strictjson.RefuseUnknown) // Check (nesting ≤ 32) once, then the exact decode
	if errors.Is(err, strictjson.ErrNotStrict) {
		return requestFrame{}, NewError(CodeInvalid, "the frame is not one strict JSON value")
	}
	if err != nil {
		w = wireRequest{ID: exactID(body)}
	}
	id := idOf(w.ID)
	switch {
	case err != nil:
		return requestFrame{ID: id}, NewError(CodeInvalid, "the frame is not a request object")
	case id == 0:
		return requestFrame{}, NewError(CodeInvalid, "id must be an integer from 1 to 2^53 - 1")
	case w.V == nil || *w.V != ProtocolVersion:
		return requestFrame{ID: id}, NewError(CodeInvalid, "v must be 1")
	case w.Verb == nil || !VerbCode(*w.Verb):
		return requestFrame{ID: id}, NewError(CodeInvalid, "verb is not a verb code")
	case !isObject(w.Args):
		return requestFrame{ID: id}, NewError(CodeInvalid, "args must be an object")
	}
	return requestFrame{V: ProtocolVersion, ID: id, Verb: *w.Verb, Args: w.Args}, nil
}

// idOf reads an id: a JSON integer from 1 to 2^53 − 1 in plain decimal (a string, a fraction or
// an exponent is no id).
func idOf(raw json.RawMessage) int64 {
	if len(raw) == 0 || raw[0] < '1' || raw[0] > '9' {
		return 0
	}
	v, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || v < 1 || v > MaxID {
		return 0
	}
	return v
}

// exactID is the frame's id member by its exact name, for the answer to a frame whose other
// members are wrong.
func exactID(body []byte) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return nil
	}
	return m["id"]
}

func isObject(raw json.RawMessage) bool {
	t := bytes.TrimLeft(raw, " \t\r\n")
	return len(t) > 0 && t[0] == '{'
}

// VerbCode reports whether s is a verb code: dot-separated parts of [a-z][a-z0-9_]*, at most 64
// bytes (status.get, own_action.begin, speed.ookla_clear).
func VerbCode(s string) bool {
	if len(s) == 0 || len(s) > maxVerbBytes {
		return false
	}
	start := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case start && c >= 'a' && c <= 'z':
			start = false
		case !start && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'):
		case !start && c == '.':
			start = true
		default:
			return false
		}
	}
	return !start
}

// wireAnswer is an answer or a stream event as a client reads it.
type wireAnswer struct {
	V      *int            `json:"v"`
	ID     json.RawMessage `json:"id"`
	OK     *bool           `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	Event  json.RawMessage `json:"event"`
}

var errProtocol = errors.New("the server's frame breaks the protocol")

// decodeAnswer reads the answer to request id: {v, id, ok: true, result} or {v, id, ok: false,
// error} with the one error body; anything else is a protocol fault.
func decodeAnswer(line []byte, id int64) (json.RawMessage, *Error, error) {
	w, got, err := decodeWire(line)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case got != id && !(got == 0 && w.OK != nil && !*w.OK):
		return nil, nil, errProtocol // id 0 only for an error before the request was read (busy, frame limit)
	case w.OK == nil || w.Event != nil:
		return nil, nil, errProtocol
	case *w.OK && w.Error == nil && isObject(w.Result):
		return w.Result, nil, nil
	case !*w.OK && w.Result == nil && w.Error != nil:
		e, err := CheckErrorBody(w.Error)
		if err != nil {
			return nil, nil, errProtocol
		}
		return nil, e, nil
	}
	return nil, nil, errProtocol
}

// decodeEvent reads one event of the stream of request id: {v, id, event} with an object event.
func decodeEvent(line []byte, id int64) (json.RawMessage, error) {
	w, got, err := decodeWire(line)
	if err != nil {
		return nil, err
	}
	if got != id || w.OK != nil || w.Result != nil || w.Error != nil || !isObject(w.Event) {
		return nil, errProtocol
	}
	return w.Event, nil
}

func decodeWire(line []byte) (wireAnswer, int64, error) {
	body := bytes.TrimSuffix(line, []byte("\n"))
	var w wireAnswer
	if err := strictjson.Decode(body, &w, strictjson.RefuseUnknown); err != nil || w.V == nil || *w.V != ProtocolVersion || w.ID == nil {
		return wireAnswer{}, 0, errProtocol
	}
	if string(w.ID) == "0" {
		return w, 0, nil
	}
	id := idOf(w.ID)
	if id == 0 {
		return wireAnswer{}, 0, errProtocol
	}
	return w, id, nil
}
