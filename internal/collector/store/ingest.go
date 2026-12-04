//go:build !router

package store

import (
	"errors"
	"strings"

	"nmb/internal/collector/wire"
)

// Who is the authenticated sender of one request.
type Who struct {
	Token    string // the token's name
	MaxBoxes int64  // 0: no limit (a token the Python server made)
	Source   string // the peer's address, for the upload record
	NowMs    int64  // the server's clock, ms UTC
}

// Report rules (brief S-13 5.3): the 72 received last per box, at most one per window.
const (
	keepReports  = 72
	reportWindow = 10 * 60 * 1000
)

// errRefused rolls a transaction back for a refusal; the refusal itself travels beside it.
var errRefused = errors.New("store: refused")

// Ingest stores one decoded /api/ingest body in one transaction: binding of the box to its
// first token, the box's row caps, the rows, the corrections of the box's own rows, and with
// share_diagnostics the events and the report. A repeat of a stored row adds nothing. The
// refusal is RefNone when the body was stored.
func (s *Store) Ingest(w Who, in *wire.Ingest) (wire.Added, wire.Refusal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var added wire.Added
	ref := wire.RefNone
	err := s.tx(func() error {
		var err error
		added, ref, err = s.ingestTx(w, in)
		return err
	})
	if errors.Is(err, errRefused) {
		return wire.Added{}, ref, nil
	}
	if err != nil {
		return wire.Added{}, wire.RefInternal, err
	}
	return added, ref, nil
}

func (s *Store) ingestTx(w Who, in *wire.Ingest) (wire.Added, wire.Refusal, error) {
	if r, err := s.binding(in.BoxUID, w); r != wire.RefNone || err != nil {
		return wire.Added{}, r, refusedOr(err)
	}
	if err := s.upsertBox(w, in); err != nil {
		return wire.Added{}, wire.RefNone, err
	}
	if _, err := s.exec(sqlUploadStart, w.NowMs, in.BoxUID, w.Token, w.Source, wire.PathIngest); err != nil {
		return wire.Added{}, wire.RefNone, err
	}
	uploadID := s.c.LastInsertRowID()
	if r, err := s.capped(in.BoxUID, in); r != wire.RefNone || err != nil {
		// the box row and the upload record stay (a consent change is never lost)
		_, _ = s.exec(sqlUploadRefusal, r.Code(), uploadID)
		return wire.Added{}, r, err
	}
	a, err := s.rows(w, in, uploadID)
	if err != nil {
		return wire.Added{}, wire.RefNone, err
	}
	_, err = s.exec(sqlUploadCounts, a.Speedtests, a.PingHours, a.Events, a.Diagnostics, a.Corrected,
		repeats(in, a), uploadID)
	return a, wire.RefNone, err
}

func refusedOr(err error) error {
	if err != nil {
		return err
	}
	return errRefused
}

// repeats is how many speed rows of the body were already stored.
func repeats(in *wire.Ingest, a wire.Added) int64 {
	st := in.Stats()
	return int64(st.Elements[wire.KindSpeed]-st.Skipped[wire.KindSpeed]) - a.Speedtests
}

// binding refuses a box bound to another token, a box without a token (orphaned: its token was
// revoked, or an old Python row), and a new box past the token's box limit.
func (s *Store) binding(uid string, w Who) (wire.Refusal, error) {
	owner, found, err := s.text(sqlBoxToken, uid)
	if err != nil {
		return wire.RefNone, err
	}
	if found || s.boxExists(uid) {
		if owner != w.Token {
			return wire.RefOtherToken, nil
		}
		return wire.RefNone, nil
	}
	if w.MaxBoxes <= 0 {
		return wire.RefNone, nil
	}
	n, _, err := s.one(sqlTokenBoxes, w.Token)
	if err != nil {
		return wire.RefNone, err
	}
	if n >= w.MaxBoxes {
		return wire.RefBoxLimit, nil
	}
	return wire.RefNone, nil
}

func (s *Store) boxExists(uid string) bool {
	_, ok, _ := s.one(sqlBoxExists, uid)
	return ok
}

func (s *Store) upsertBox(w Who, in *wire.Ingest) error {
	_, err := s.exec(sqlBoxUpsert, in.BoxUID, in.BoxName, in.CaseID, in.ISP[wire.IspName], in.ISP[wire.IspAccountID],
		in.ISP[wire.IspContractDownMbps], in.ISP[wire.IspContractUpMbps], in.ISP[wire.IspConnectionType],
		in.AppVersion, w.Token, w.Source, w.NowMs, in.ShareDiagnostics, in.AllowRemoteControl)
	if err != nil || in.CaseID.Kind != wire.Text || strings.TrimSpace(string(in.CaseID.B)) == "" {
		return err
	}
	_, err = s.exec(sqlCaseUpsert, in.BoxUID, in.CaseID, w.NowMs)
	return err
}

// capped refuses a body when the box already holds its cap of a kind the body adds to.
func (s *Store) capped(uid string, in *wire.Ingest) (wire.Refusal, error) {
	st := in.Stats()
	checks := []struct {
		kind  int
		sql   string
		limit int64
	}{
		{wire.KindSpeed, sqlCountSpeed, s.Limits.SpeedPerBox},
		{wire.KindPing, sqlCountPing, s.Limits.PingPerBox},
		{wire.KindEvent, sqlCountEvent, s.Limits.EventPerBox},
	}
	for _, c := range checks {
		if st.Elements[c.kind] == 0 {
			continue
		}
		n, _, err := s.one(c.sql, uid)
		if err != nil {
			return wire.RefNone, err
		}
		if n+int64(st.Elements[c.kind]) > c.limit {
			return wire.RefStorageBox, nil
		}
	}
	return wire.RefNone, nil
}
