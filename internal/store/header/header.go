// Package header is the database file guard of brief C-02 (2.7 source and destination guard,
// 2.8 steps 2, 3 and 5; section 4.4): it reads the 100-byte SQLite header and decides whether a
// file is NMB's own database of a schema version this build knows. It never opens the file as a
// database, so a foreign or damaged file is judged before SQLite sees it.
package header

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Size is the length of SQLite's file header (sqlite.org fileformat 1.3).
const Size = 100

// Offsets in the header; every multi-byte field is big-endian (sqlite.org fileformat 1.3).
const (
	offPageSize    = 16
	offUserVersion = 60
	offAppID       = 68
)

// Magic is the first 16 bytes of every SQLite 3 database.
const Magic = "SQLite format 3\x00"

// AppIDNMB1 is the application_id of a native NMB database: the bytes "NMB1" (F-04b 3.2).
const AppIDNMB1 uint32 = 0x4E4D4231

// Schema versions this build knows (F-04b 3.2: user_version 2; 3 adds wifi_sample, brief N-07a;
// 4 adds ooni_measurement, package GAPS-LAST).
const (
	MinKnownVersion uint32 = 2
	MaxKnownVersion uint32 = 4
)

// Page size bounds of SQLite (fileformat 1.3.2); the stored value 1 means the maximum.
const (
	minPageSize   = 512
	maxPageSize   = 65536
	pageSizeIsMax = 1
)

// Reason codes of a refused file (db_refused / snapshot_failed, brief 2.7 and 2.8). An older
// native version is not refused for good: the caller runs the native upgrade (F-04b 3.10).
const (
	ReasonForeign = "foreign_file"
	ReasonNewer   = "newer_version"
	ReasonOlder   = "older_version"
)

// Info is the decoded part of a header.
type Info struct {
	AppID       uint32
	UserVersion uint32
	PageSize    uint32
}

// RefusedError says why a file is not used; Reason is a code, never text for the owner.
type RefusedError struct {
	Reason string
	Detail string
}

func (e *RefusedError) Error() string { return "header: " + e.Reason + ": " + e.Detail }

// Decode reads the fields of a header. It checks only the length, the magic and the page size,
// so the migration can also look at a Python file (application_id 0).
func Decode(b []byte) (Info, error) {
	if len(b) < Size {
		return Info{}, &RefusedError{ReasonForeign, fmt.Sprintf("%d bytes, want %d", len(b), Size)}
	}
	if !bytes.Equal(b[:len(Magic)], []byte(Magic)) {
		return Info{}, &RefusedError{ReasonForeign, "no SQLite magic"}
	}
	ps := uint32(binary.BigEndian.Uint16(b[offPageSize:]))
	if ps == pageSizeIsMax {
		ps = maxPageSize
	}
	if ps < minPageSize || ps&(ps-1) != 0 {
		return Info{}, &RefusedError{ReasonForeign, fmt.Sprintf("page size %d", ps)}
	}
	return Info{
		AppID:       binary.BigEndian.Uint32(b[offAppID:]),
		UserVersion: binary.BigEndian.Uint32(b[offUserVersion:]),
		PageSize:    ps,
	}, nil
}

// CheckNative accepts only a native database of a version this build knows.
func CheckNative(b []byte) (Info, error) {
	in, err := Decode(b)
	if err != nil {
		return in, err
	}
	switch {
	case in.AppID != AppIDNMB1:
		return in, &RefusedError{ReasonForeign, fmt.Sprintf("application_id %#08x", in.AppID)}
	case in.UserVersion > MaxKnownVersion:
		return in, &RefusedError{ReasonNewer, fmt.Sprintf("user_version %d", in.UserVersion)}
	case in.UserVersion < MinKnownVersion:
		return in, &RefusedError{ReasonOlder, fmt.Sprintf("user_version %d", in.UserVersion)}
	}
	return in, nil
}

// Read reads exactly one header from r (a descriptor the caller opened with O_NOFOLLOW).
func Read(r io.Reader) ([]byte, error) {
	b := make([]byte, Size)
	if _, err := io.ReadFull(r, b); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, &RefusedError{ReasonForeign, "file shorter than a header"}
		}
		return nil, fmt.Errorf("header: read: %w", err)
	}
	return b, nil
}
