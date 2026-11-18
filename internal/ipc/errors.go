package ipc

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"nmb/internal/statefile/strictjson"
)

// Code is an IPC error code (F-04c 3.10.1).
type Code string

// The codes.
const (
	CodeRefused     Code = "refused"
	CodeInvalid     Code = "invalid"
	CodeUnknownVerb Code = "unknown_verb"
	CodeBusy        Code = "busy"
	CodeUnavailable Code = "unavailable"
	CodeTimeout     Code = "timeout"
	CodeInternal    Code = "internal"
)

// Codes lists every code.
func Codes() []Code {
	return []Code{CodeRefused, CodeInvalid, CodeUnknownVerb, CodeBusy, CodeUnavailable, CodeTimeout, CodeInternal}
}

// KeyPrefix is the namespace of the codes' translation keys (namespace ipc, owner C-03, F-04f
// 4.2.2): the key of a code is KeyPrefix + code.
const KeyPrefix = "ipc.error."

// Reasons in an error's params (reason), for a client to tell refusals apart.
const (
	ReasonPeerMismatch = "peer_mismatch" // the server is not the expected user (O-F04-425)
	ReasonNotCaller    = "not_caller"    // the peer may not call the verb
	ReasonNotOwnSource = "not_own_source"
	ReasonFrameLimit   = "frame_limit"
)

// Error is the one error body of the API (F-04e 4.8), reused in IPC: code, key and detail
// always, params and issues optional. detail is English text of at most 1 KiB for developers,
// never a secret and never an outside error's text.
type Error struct {
	Code   Code           `json:"code"`
	Key    string         `json:"key"`
	Detail string         `json:"detail"`
	Params map[string]any `json:"params,omitempty"`
	Issues []Issue        `json:"issues,omitempty"`
}

// Issue is one validation issue of an error body (F-04e 4.8).
type Issue struct {
	Field  string         `json:"field"`
	Code   string         `json:"code"`
	Key    string         `json:"key"`
	Params map[string]any `json:"params,omitempty"`
}

// NewError returns the error body of code, with detail cut to 1 KiB at a character boundary.
// An unknown code becomes internal.
func NewError(code Code, detail string) *Error {
	if !slices.Contains(Codes(), code) {
		code = CodeInternal
	}
	return &Error{Code: code, Key: KeyPrefix + string(code), Detail: cutDetail(detail)}
}

// WithReason adds params.reason.
func (e *Error) WithReason(reason string) *Error {
	if e.Params == nil {
		e.Params = map[string]any{}
	}
	e.Params["reason"] = reason
	return e
}

func (e *Error) Error() string { return "ipc " + string(e.Code) + ": " + e.Detail }

// Reason returns params.reason, or "".
func (e *Error) Reason() string {
	s, _ := e.Params["reason"].(string)
	return s
}

// CodeOf returns the code of an *Error, or "" for any other error.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func cutDetail(s string) string {
	if !utf8.ValidString(s) {
		s = string(bytes.ToValidUTF8([]byte(s), []byte("�")))
	}
	if len(s) <= MaxDetailBytes {
		return s
	}
	cut := MaxDetailBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// CheckErrorBody checks raw against the one error body (O-F04-293): exactly the members code,
// key, detail and optionally params and issues, by their exact names; code one of Codes; key
// ipc.error.<code>; detail at most 1 KiB. A client refuses any other error body.
func CheckErrorBody(raw []byte) (*Error, error) {
	var body struct {
		Code   *Code          `json:"code"`
		Key    *string        `json:"key"`
		Detail *string        `json:"detail"`
		Params map[string]any `json:"params"`
		Issues []Issue        `json:"issues"`
	}
	if err := strictjson.Decode(raw, &body, strictjson.RefuseUnknown); err != nil {
		return nil, fmt.Errorf("error body: %w", err)
	}
	switch {
	case body.Code == nil || body.Key == nil || body.Detail == nil:
		return nil, errors.New("error body without code, key or detail")
	case !slices.Contains(Codes(), *body.Code):
		return nil, errors.New("error body with an unknown code")
	case *body.Key != KeyPrefix+string(*body.Code):
		return nil, errors.New("error body whose key is not ipc.error.<code>")
	case len(*body.Detail) > MaxDetailBytes:
		return nil, errors.New("error body with a detail over 1 KiB")
	}
	return &Error{Code: *body.Code, Key: *body.Key, Detail: *body.Detail, Params: body.Params, Issues: body.Issues}, nil
}
