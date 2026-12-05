//go:build !router

package store

import (
	"errors"

	"nmb/internal/collector/wire"
)

// errIncomplete says an iterator did not pass every element the validating pass counted: the
// body or the decoder changed under it, and nothing of the body is stored.
var errIncomplete = errors.New("store: body changed while it was read")

// rows stores the lists of one body. Every stored row carries the server's time of receipt and
// the upload it came with (brief 5.3).
func (s *Store) rows(w Who, in *wire.Ingest, upload int64) (wire.Added, error) {
	var a wire.Added
	var err error
	if a.Speedtests, err = s.speedRows(w, in, upload); err != nil {
		return a, err
	}
	if a.PingHours, err = s.pingRows(w, in, upload); err != nil {
		return a, err
	}
	if a.Corrected, err = s.corrections(in); err != nil {
		return a, err
	}
	if !in.ShareDiagnostics {
		return a, nil
	}
	if a.Events, err = s.eventRows(w, in, upload); err != nil {
		return a, err
	}
	a.Diagnostics, err = s.report(w, in, upload)
	return a, err
}

func (s *Store) speedRows(w Who, in *wire.Ingest, upload int64) (int64, error) {
	var row wire.SpeedRow
	var n int64
	args := make([]any, 0, wire.NumSpeedFields+3)
	it := in.Speedtests()
	for it.Next(&row) {
		args = append(args[:0], in.BoxUID)
		for k := range row.Vals {
			args = append(args, row.Vals[k])
		}
		args = append(args, w.NowMs, upload)
		c, err := s.exec(sqlSpeedInsert, args...)
		if err != nil {
			return n, err
		}
		n += c
	}
	if !it.Complete() {
		return n, errIncomplete
	}
	return n, nil
}

func (s *Store) pingRows(w Who, in *wire.Ingest, upload int64) (int64, error) {
	var row wire.PingHour
	var n int64
	args := make([]any, 0, wire.NumPingFields+3)
	it := in.PingHours()
	for it.Next(&row) {
		args = append(args[:0], in.BoxUID)
		for k := range row.Vals {
			args = append(args, row.Vals[k])
		}
		args = append(args, w.NowMs, upload)
		if _, err := s.exec(sqlPingUpsert, args...); err != nil {
			return n, err
		}
		n++
	}
	if !it.Complete() {
		return n, errIncomplete
	}
	return n, nil
}

// corrections apply only to the box's own stored rows; the column comes from the fixed table.
func (s *Store) corrections(in *wire.Ingest) (int64, error) {
	var c wire.Correction
	var n int64
	it := in.Corrections()
	for it.Next(&c) {
		sql, ok := correctionSQL(c.Field)
		if !ok {
			continue
		}
		k, err := s.exec(sql, c.Value, in.BoxUID, c.ID)
		if err != nil {
			return n, err
		}
		n += k
	}
	if !it.Complete() {
		return n, errIncomplete
	}
	return n, nil
}

func (s *Store) eventRows(w Who, in *wire.Ingest, upload int64) (int64, error) {
	var row wire.Event
	var n int64
	args := make([]any, 0, wire.NumEventFields+3)
	it := in.Events()
	for it.Next(&row) {
		args = append(args[:0], in.BoxUID)
		for k := range row.Vals {
			args = append(args, row.Vals[k])
		}
		args = append(args, w.NowMs, upload)
		c, err := s.exec(sqlEventInsert, args...)
		if err != nil {
			return n, err
		}
		n += c
	}
	if !it.Complete() {
		return n, errIncomplete
	}
	return n, nil
}

// report stores the diagnostics report: at most one per box in reportWindow (by the server's
// clock, so a made-up ts cannot push the real ones out), the keepReports received last kept.
func (s *Store) report(w Who, in *wire.Ingest, upload int64) (int64, error) {
	if in.Diagnostics != wire.DiagOK {
		return 0, nil
	}
	last, ok, err := s.one(sqlReportLast, in.BoxUID)
	if err != nil || ok && w.NowMs-last < reportWindow {
		return 0, err
	}
	n, err := s.exec(sqlReportInsert, in.BoxUID, in.DiagnosticsTS, string(in.Markdown(nil)), w.NowMs, upload)
	if err != nil {
		return 0, err
	}
	_, err = s.exec(sqlReportTrim, in.BoxUID, in.BoxUID, int64(keepReports))
	return n, err
}
