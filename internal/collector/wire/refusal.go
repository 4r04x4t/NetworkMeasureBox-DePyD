package wire

// Refusal is one of the fixed answers that refuse a request (brief S-13 5.1: no answer carries
// any part of the request). RefNone means "not refused"; it is not an answer, and its Code,
// Status and Text are those of RefInternal.
type Refusal uint8

// The refusals of the box routes. The decoders of this package return the first group; the
// second group is the server's (S-13c) and is kept here so that every text has one place.
const (
	RefNone Refusal = iota
	RefEmptyBody
	RefBodyTooLarge
	RefInvalidJSON
	RefNotObject
	RefDuplicate
	RefDepth
	RefNameTooLong
	RefTooManyUnknown
	RefShape
	RefTooManyRows
	RefTooManyResults
	RefProtocol
	RefBoxUID

	RefInvalidToken
	RefOtherToken
	RefBoxLimit
	RefTransferEncoding
	RefMethod
	RefEncoding
	RefRate
	RefStorageBox
	RefStorageToken
	RefConflictLimit
	RefStorageFull
	RefBusy
	RefSettings

	RefNotShared
	RefBadLine
	RefSequenceGap
	RefAuditConflict
	RefChainLimit
	RefAuditConflictLimit
	RefAuditFull
	RefLogsFull
	RefInternal // the server's own fault, never a body's: also what RefNone reads as an answer
	numRefusals
)

type refusalRow struct {
	code   string
	status int
	text   string
}

// refusalOf is the table of spec/api/collector.json "errors".
//
//nmb:allow-long one line per refusal: a table, not logic
func refusalOf(r Refusal) refusalRow {
	switch r {
	case RefEmptyBody:
		return refusalRow{"empty_body", 400, "empty body"}
	case RefBodyTooLarge:
		return refusalRow{"body_too_large", 413, "body too large"}
	case RefInvalidJSON:
		return refusalRow{"invalid_json", 400, "invalid json"}
	case RefNotObject:
		return refusalRow{"not_an_object", 400, "expected a JSON object"}
	case RefDuplicate:
		return refusalRow{"duplicate_member", 400, "duplicate member"}
	case RefDepth:
		return refusalRow{"nesting_too_deep", 400, "nesting too deep"}
	case RefNameTooLong:
		return refusalRow{"member_name_too_long", 400, "member name too long"}
	case RefTooManyUnknown:
		return refusalRow{"too_many_unknown_members", 400, "too many unknown members"}
	case RefShape:
		return refusalRow{"wrong_shape", 400, "wrong shape"}
	case RefTooManyRows:
		return refusalRow{"too_many_rows", 400, "too many rows in one upload"}
	case RefTooManyResults:
		return refusalRow{"too_many_results", 400, "too many results"}
	case RefProtocol:
		return refusalRow{"unsupported_protocol", 400, "unsupported protocol"}
	case RefBoxUID:
		return refusalRow{"invalid_box_uid", 400, "invalid box_uid"}
	}
	return serverRefusalOf(r)
}

// serverRefusalOf holds the refusals the server makes. RefNone and every value outside the list
// read as the internal error: asking for the answer of "not refused" is a fault of the caller,
// and it must never become an answer that looks like a success or like a fault of the box.
func serverRefusalOf(r Refusal) refusalRow {
	switch r {
	case RefInvalidToken:
		return refusalRow{"invalid_token", 401, "invalid token"}
	case RefOtherToken:
		return refusalRow{"other_token", 403, "this box uploads with another token"}
	case RefBoxLimit:
		return refusalRow{"box_limit", 403, "box limit of this token reached"}
	case RefTransferEncoding:
		return refusalRow{"transfer_encoding", 400, "transfer encoding not supported"}
	case RefMethod:
		return refusalRow{"method_not_allowed", 405, "method not allowed"}
	case RefEncoding:
		return refusalRow{"unsupported_encoding", 415, "unsupported encoding"}
	case RefRate:
		return refusalRow{"too_many_requests", 429, "too many requests"}
	case RefStorageBox:
		return refusalRow{"storage_limit_box", 507, "storage limit of this box reached"}
	case RefStorageToken:
		return refusalRow{"storage_limit_token", 507, "storage limit of this token reached"}
	case RefConflictLimit:
		return refusalRow{"conflict_limit_box", 507, "conflict limit of this box reached"}
	case RefStorageFull:
		return refusalRow{"storage_full", 503, "storage full"}
	case RefBusy:
		return refusalRow{"busy", 503, "busy, try later"}
	case RefSettings:
		return refusalRow{"settings_unavailable", 503, "settings unavailable"}
	}
	return logsRefusalOf(r)
}

// logsRefusalOf holds the refusals of the log and audit intake (brief S-13 7.1, 7.3); every
// other value reads as the internal error.
func logsRefusalOf(r Refusal) refusalRow {
	switch r {
	case RefNotShared:
		return refusalRow{"not_shared", 400, "not shared"}
	case RefBadLine:
		return refusalRow{"invalid_line", 400, "invalid line"}
	case RefSequenceGap:
		return refusalRow{"sequence_gap", 400, "sequence gap"}
	case RefAuditConflict:
		return refusalRow{"audit_conflict", 409, "audit conflict"}
	case RefChainLimit:
		return refusalRow{"audit_chain_limit", 507, "audit chain limit"}
	case RefAuditConflictLimit:
		return refusalRow{"audit_conflict_limit", 507, "audit conflict limit"}
	case RefAuditFull:
		return refusalRow{"audit_full", 507, "audit full"}
	case RefLogsFull:
		return refusalRow{"log_storage_full", 507, "log storage full"}
	}
	return refusalRow{"internal_error", 500, "internal error"}
}

// Code is the refusal's name in the specification and in log lines.
func (r Refusal) Code() string { return refusalOf(r).code }

// Status is the HTTP status of the answer.
func (r Refusal) Status() int { return refusalOf(r).status }

// Text is the fixed "error" text of the answer.
func (r Refusal) Text() string { return refusalOf(r).text }
