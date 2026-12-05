//go:build !router

package server

import (
	"encoding/json"
	"net/http"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
)

// The log and audit intake of native boxes (brief S-13 7.1 to 7.3; B-1). Nothing of a line is
// written to the server's own log; the box id is checked by the strict rule before any use.
const (
	evAuditChain    = "collector_audit_chain_new"
	evAuditConflict = "collector_audit_conflict"
	evLogsStored    = "collector_logs_stored"
)

// importedLogCap is the log share of a token without a box limit (brief 5.3).
const importedLogCap = 8 << 30

// withheld replaces a log line the server's shape scrub broke (it is stored, not dropped,
// and says so).
var withheld = []byte(`{"withheld":"scrub_broke_line"}`)

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	c, ok := s.admit(w, r, wire.MaxLogsBody)
	if !ok {
		return
	}
	defer s.release(c)
	if s.lowSpace() {
		s.refuseSpace(w)
		return
	}
	l, ref := wire.ParseLogs(c.body)
	if ref != wire.RefNone {
		s.refuse(w, r, ref, false)
		return
	}
	if !s.boxRateOK(w, r, c, l.BoxUID) {
		return
	}
	if l.Kind == wire.LogKindAudit {
		s.audit(w, r, c, l)
		return
	}
	s.logLines(w, r, c, l)
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request, c *call, l *wire.Logs) {
	res, ref, err := s.o.Store.Audit(c.who, l)
	if err != nil {
		s.storeFailed(w, r, ref, err)
		return
	}
	if res.NewChain {
		s.o.Log.Warn(evAuditChain, "a box opened a new audit chain; see check and the box page", obslog.Str("box", l.BoxUID))
	}
	switch ref {
	case wire.RefNone:
		s.answer(w, http.StatusOK, wire.AppendLogsAck(nil, res.Acked, res.Stored), "")
	case wire.RefSequenceGap, wire.RefAuditConflict:
		if ref == wire.RefAuditConflict {
			s.o.Log.Warn(evAuditConflict, "audit records conflict with the stored stream; see the box page", obslog.Str("box", l.BoxUID))
		}
		s.answer(w, ref.Status(), wire.AppendRefusalAcked(nil, ref, res.Acked), "")
	default:
		s.refuse(w, r, ref, false)
	}
}

func (s *Server) logLines(w http.ResponseWriter, r *http.Request, c *call, l *wire.Logs) {
	if s.o.Logs == nil {
		s.refuse(w, r, wire.RefInternal, false)
		return
	}
	upload, ref, err := s.o.Store.LogUpload(c.who, l.BoxUID, int64(l.Lines()), l.Dropped)
	if s.storeFailed(w, r, ref, err) {
		return
	}
	q, err := s.quota(c)
	if err == nil {
		ref, err = s.o.Logs.Append(l.BoxUID, s.o.Clock.Wall(), s.scrubbed(l), q)
	}
	if err != nil {
		s.o.Log.Error(evStoreErr, "log lines not stored", err)
		ref = wire.RefBusy
	}
	if ref != wire.RefNone {
		_ = s.o.Store.LogRefused(upload, ref.Code())
		s.refuse(w, r, ref, false)
		return
	}
	s.o.Log.Debug(evLogsStored, "log lines stored", obslog.Int("lines", int64(l.Lines())), obslog.Int("dropped", l.Dropped))
	s.answer(w, http.StatusOK, wire.AppendLogsAck(nil, l.LastSeq(), int64(l.Lines())), "")
}

// quota is the log share of the request's token: its boxes and the per-box cap times its box
// limit.
func (s *Server) quota(c *call) (logstore.Quota, error) {
	boxes, err := s.o.Store.TokenBoxes(c.tok.Name)
	if err != nil {
		return logstore.Quota{}, err
	}
	limit := int64(importedLogCap)
	if c.tok.MaxBoxes > 0 {
		limit = c.tok.MaxBoxes * s.o.LogCaps.PerBox
	}
	return logstore.Quota{Boxes: boxes, Cap: limit}, nil
}

// scrubbed runs the server's shape scrub over each log line (brief 12.4, Q-8); a line the
// scrub left as no JSON object is stored as the withheld mark.
func (s *Server) scrubbed(l *wire.Logs) [][]byte {
	out := make([][]byte, l.Lines())
	for i := range out {
		line := l.Line(i)
		if s.o.Scrub != nil {
			line = s.o.Scrub(nil, line)
		}
		if !json.Valid(line) || line[0] != '{' {
			line = withheld
		}
		out[i] = line
	}
	return out
}
