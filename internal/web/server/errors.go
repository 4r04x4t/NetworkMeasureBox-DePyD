//go:build !router

package server

import (
	"encoding/json"
	"html"
	"net/http"
	"strconv"
)

// The one error body (F-04e 4.8): every refusal of an /api/ address is this JSON object with a
// real HTTP status. A code is data; the words come from the translation key at display time.
// Detail is English for logs and developers and never holds a value of the request.

// Error codes (F-04e 4.8). Only the codes this package answers itself are named here; a handler
// of another area may answer any code of statusOf.
const (
	CodeInvalidJSON      = "invalid_json"
	CodeNotObject        = "not_object"
	CodeDuplicateKey     = "duplicate_key"
	CodeUnknownField     = "unknown_field"
	CodeUnknownParam     = "unknown_param"
	CodeDuplicateParam   = "duplicate_param"
	CodeMissingField     = "missing_field"
	CodeType             = "type"
	CodeRange            = "range"
	CodeLength           = "length"
	CodeNotAllowed       = "not_allowed"
	CodePattern          = "pattern"
	CodeControlChar      = "control_char"
	CodeInvalid          = "invalid"
	CodeUnauthenticated  = "unauthenticated"
	CodeBadCredentials   = "bad_credentials"
	CodeSessionExpired   = "session_expired"
	CodeForbidden        = "forbidden"
	CodeCSRF             = "csrf"
	CodeCrossOrigin      = "cross_origin"
	CodeUntrustedNetwork = "untrusted_network"
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeNotConfigured    = "not_configured"
	CodePayloadTooLarge  = "payload_too_large"
	CodeUnsupportedMedia = "unsupported_media_type"
	CodeHost             = "host"
	CodeRateLimited      = "rate_limited"
	CodeLoginLocked      = "login_locked"
	CodeInternal         = "internal"
	CodeUnavailable      = "unavailable"
	CodeOverloaded       = "overloaded"
	CodeTLSFailed        = "tls_failed"
)

// Codes of package S-01h (brief D9), pending in F-04e 4.8 until its owner merges them.
const (
	CodePasswordChangeRequired = "password_change_required"
	CodeCredentialsManaged     = "credentials_managed"
	CodeWeak                   = "weak"
	CodeSame                   = "same"
)

const (
	keyPrefix       = "api.error."
	keyUnknownLang  = "i18n.error.unknown_language"
	maxIssues       = 50
	maxDetailBytes  = 1024
	maxEchoedName   = 64
	typeJSON        = "application/json; charset=utf-8"
	typeHTML        = "text/html; charset=utf-8"
	cacheNever      = "no-store"
	statusMisdirect = 421
)

// Issue is one refused member of a body or a query.
type Issue struct {
	Field  string         `json:"field,omitempty"`
	Code   string         `json:"code"`
	Key    string         `json:"key"`
	Params map[string]any `json:"params,omitempty"`
}

// Error is the error object of an answer. Key is api.error.<code> when left empty.
type Error struct {
	Code        string         `json:"code"`
	Key         string         `json:"key"`
	Detail      string         `json:"detail"`
	Params      map[string]any `json:"params,omitempty"`
	Issues      []Issue        `json:"issues,omitempty"`
	RetryAfterS int64          `json:"retry_after_s,omitempty"`
	allow       string         // the Allow header of 405
}

func errCode(code, detail string) *Error { return &Error{Code: code, Detail: detail} }

// statusOf is the HTTP status of a code (the table of F-04e 4.8); a code that is not in the
// table is a fault of the box.
func statusOf(code string) int {
	switch code {
	case CodeInvalidJSON, CodeNotObject, CodeDuplicateKey, CodeUnknownField, CodeUnknownParam, CodeDuplicateParam,
		CodeMissingField, CodeType, CodeRange, CodeLength, CodeNotAllowed, CodePattern, CodeControlChar, CodeInvalid,
		CodeWeak, CodeSame, "whitespace", "secret_empty_use_clear", "confirm_required", "peer_refused":
		return http.StatusBadRequest
	case CodeUnauthenticated, CodeBadCredentials, CodeSessionExpired:
		return http.StatusUnauthorized
	case CodeForbidden, CodeCSRF, CodeCrossOrigin, CodeUntrustedNetwork, CodePasswordChangeRequired, "maintenance_required":
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case CodeNotConfigured, CodeCredentialsManaged, "busy", "paused", "terms_required", "cap_decision_needed", "cap_reached", "feature_off",
		"exists", "not_running", "conflict", "no_boot_partition", "no_key", "full", "maint_no_remote_target",
		"maint_remote_unreachable":
		return http.StatusConflict
	}
	return statusOfServer(code)
}

func statusOfServer(code string) int {
	switch code {
	case "length_required":
		return http.StatusLengthRequired
	case CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeUnsupportedMedia:
		return http.StatusUnsupportedMediaType
	case CodeHost:
		return statusMisdirect
	case CodeRateLimited, CodeLoginLocked:
		return http.StatusTooManyRequests
	case "not_supported":
		return http.StatusNotImplemented
	case "upstream":
		return http.StatusBadGateway
	case CodeUnavailable, CodeOverloaded, CodeTLSFailed, "tool_missing", "db_unavailable", "component_on_python":
		return http.StatusServiceUnavailable
	case "timeout":
		return http.StatusGatewayTimeout
	case "storage_full":
		return http.StatusInsufficientStorage
	}
	return http.StatusInternalServerError
}

// errorBody is the JSON of an error answer; Key and the issues' keys are filled in.
func errorBody(e *Error) []byte {
	out := *e
	if out.Key == "" {
		out.Key = keyPrefix + out.Code
	}
	if len(out.Detail) > maxDetailBytes {
		out.Detail = out.Detail[:maxDetailBytes]
	}
	if out.Detail == "" {
		out.Detail = out.Code
	}
	out.Issues = append([]Issue(nil), e.Issues...)
	for i := range out.Issues {
		if out.Issues[i].Key == "" {
			out.Issues[i].Key = keyPrefix + out.Issues[i].Code
		}
	}
	body, err := json.Marshal(struct {
		Error Error `json:"error"`
	}{out})
	if err != nil { // a params value that cannot be encoded: a fault of the box, said without it
		return []byte(`{"error":{"code":"internal","key":"api.error.internal","detail":"error body not encodable"}}`)
	}
	return body
}

func refusalHeaders(h http.Header, e *Error, ctype string) {
	h.Set("Content-Type", ctype)
	h.Set("Cache-Control", cacheNever)
	h.Del("Content-Encoding")
	h.Del("ETag")
	if e.RetryAfterS > 0 {
		h.Set("Retry-After", strconv.FormatInt(e.RetryAfterS, 10))
	}
	if e.allow != "" {
		h.Set("Allow", e.allow)
	}
}

// writeError answers an API refusal.
func writeError(w http.ResponseWriter, e *Error) {
	refusalHeaders(w.Header(), e, typeJSON)
	body := errorBody(e)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(statusOf(e.Code))
	_, _ = w.Write(body)
}

// writeErrorPage answers a refusal of an address that is not under /api/: a document without
// script whose only content is the code, as data (F-04e 4.8, data-code). The translated words
// for it are C-06's and are not built yet.
func writeErrorPage(w http.ResponseWriter, e *Error) {
	refusalHeaders(w.Header(), e, typeHTML)
	w.Header().Set("Content-Security-Policy", cspPlain)
	code := html.EscapeString(e.Code)
	body := `<!doctype html><html><head><meta charset="utf-8"><title>` + code + `</title></head><body data-code="` +
		code + `"><p>` + code + `</p></body></html>`
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(statusOf(e.Code))
	_, _ = w.Write([]byte(body))
}
