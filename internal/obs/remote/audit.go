package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"nmb/internal/clock"
	"nmb/internal/collector/wire"
	"nmb/internal/statefile/strictjson"
)

// Errors of the audit path (brief 3.5.7): Go error values of the call, never stored or shown;
// P-05 maps them to its own codes (maint_remote_unreachable, F-04c 3.8.3).
var (
	ErrAuditQueueFull   = errors.New("remote: audit_queue_full")
	ErrAuditInvalid     = errors.New("remote: audit_invalid")
	ErrAuditUnconfirmed = errors.New("remote: audit_transport_unconfirmed")
	ErrAuditNoTarget    = errors.New("remote: no audit target")
	errAuditAfterFinal  = errors.New("remote: audit_queue_full: the closing record was taken")
)

// Limits of an audit record's check: the action code of F-04c 3.8.1 (≤ 32 printable ASCII
// characters, MSGID's limit) and the nesting of the record.
const (
	auditActionMax = 32
	auditDepth     = 8
)

// delivery is the last confirmed audit record.
type delivery struct {
	seq int64
	at  clock.BootStamp
	ts  int64
	ok  bool
}

// Delivery is what WaitDelivered returns: the record's seq and when it was confirmed.
type Delivery struct {
	Seq int64
	At  clock.BootStamp
	TS  int64
}

// AuditFacts are the audit path's facts for P-05 (its start check and its 5-minute remote_lost
// rule) and the status (details.remote.audit).
type AuditFacts struct {
	TargetSet bool
	Usable    bool // a confirming transport: syslog+tcp, syslog+tls or the collector
	// Lost: the collector refused the audit stream (409, 507, or a gap the queue cannot fill):
	// P-05 ends maintenance mode with remote_lost and refuses it until the sink is built again.
	Lost             bool
	Transport        string
	Encrypted        bool
	Queued           int
	QueuedBytes      int
	LastWrittenSeq   *int64
	LastDeliveredSeq *int64
	LastDelivered    *clock.BootStamp
	LastDeliveredTS  *int64
	UndeliveredSince *clock.BootStamp // the queue stamp of the oldest record not confirmed
}

// usable reports whether the transport can confirm a delivery (F-04c 3.8.3 point 1): never UDP,
// whose send confirms nothing; the collector by its acked answer (S-12d).
func (s *Sink) usable() bool {
	k := s.o.Target.Kind
	return (k == KindTCP || k == KindTLS || k == KindCollector) && !s.blocked
}

// AuditEnqueue hands P-05's record to the path in the same step as P-05 appends it to the local
// segment. The record must be one UTF-8 JSON object without "\n", at most 16 KiB, with seq the
// last taken plus one (the first of a process any seq ≥ 1). A full queue refuses the new record
// and keeps every queued one; one place beyond the limit is kept for the closing record of a mode
// (final), after which the path refuses until the queue is empty. Records are sent in seq order;
// the closing record therefore goes after the records still queued and before any of a later mode
// (the interim reading of B19 (c)).
func (s *Sink) AuditEnqueue(seq int64, line []byte, final bool) error {
	switch {
	case s.o.Target.Kind == KindOff:
		return ErrAuditNoTarget
	case !s.usable():
		return ErrAuditUnconfirmed
	}
	ts, action, err := auditFields(line)
	if err != nil {
		return err
	}
	frame, chain := OctetFrame(AuditMessage(line, ts, action, s.o.Hostname, s.o.PID)), ""
	if s.o.Target.Kind == KindCollector {
		if frame, chain = line, s.o.Collector.Chain(); !wire.ChainIDValid([]byte(chain)) {
			return ErrAuditInvalid
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.audit
	if seq < 1 || q.hasTaken && seq != q.lastTaken+1 {
		return ErrAuditInvalid
	}
	full := len(q.items) >= AuditQueueLines || q.bytes+len(frame) > AuditQueueBytes
	switch {
	case q.final:
		return errAuditAfterFinal
	case full && !final:
		return ErrAuditQueueFull
	}
	bs, _ := s.o.Clock.Boot()
	q.items = append(q.items, auditItem{seq: seq, chain: chain, frame: bytes.Clone(frame), queued: bs})
	q.bytes += len(frame)
	q.lastTaken, q.hasTaken = seq, true
	q.final = final
	s.poke()
	return nil
}

// auditFields checks the record and reads its ts and action for the header.
func auditFields(line []byte) (int64, string, error) {
	if len(line) == 0 || len(line) > AuditLineMax || bytes.IndexByte(line, '\n') >= 0 || !utf8.Valid(line) ||
		line[0] != '{' || strictjson.Check(line, auditDepth) != nil {
		return 0, "", ErrAuditInvalid
	}
	var r struct {
		TS     *int64  `json:"ts"`
		Action *string `json:"action"`
	}
	if err := json.Unmarshal(line, &r); err != nil || r.TS == nil || r.Action == nil || len(*r.Action) > auditActionMax ||
		printable(*r.Action, auditActionMax) != *r.Action {
		return 0, "", ErrAuditInvalid
	}
	return *r.TS, *r.Action, nil
}

// WaitDelivered returns when the record with that seq and every earlier one are confirmed, or
// with ctx's error (P-05 waits with Clock.WithTimeout(ctx, 10 s) for its check record).
func (s *Sink) WaitDelivered(ctx context.Context, seq int64) (Delivery, error) {
	for {
		s.mu.Lock()
		d, ch := s.delivered, s.confirmed
		s.mu.Unlock()
		if d.ok && d.seq >= seq {
			return Delivery{Seq: d.seq, At: d.at, TS: d.ts}, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return Delivery{}, ctx.Err()
		}
	}
}

// AuditFacts reports the audit path.
func (s *Sink) AuditFacts() AuditFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := AuditFacts{TargetSet: s.o.Target.Kind != KindOff, Usable: s.usable(), Transport: s.o.Target.Kind,
		Encrypted: s.o.Target.Encrypted(), Queued: len(s.audit.items), QueuedBytes: s.audit.bytes,
		Lost: s.state == StateRemoteLost}
	if s.hasWrit {
		w := s.written
		f.LastWrittenSeq = &w
	}
	if d := s.delivered; d.ok {
		f.LastDeliveredSeq, f.LastDelivered, f.LastDeliveredTS = &d.seq, &d.at, &d.ts
	}
	if len(s.audit.items) > 0 {
		u := s.audit.items[0].queued
		f.UndeliveredSince = &u
	}
	return f
}

// Details are the members of details.remote of the log component (brief 3.5.5).
func (s *Sink) Details() any {
	a := s.AuditFacts()
	s.mu.Lock()
	defer s.mu.Unlock()
	logPath := map[string]any{"queued": len(s.logQ.items), "dropped": s.logQ.dropped}
	if s.hasLog {
		logPath["last_delivered_ts"] = s.logLast
	}
	audit := map[string]any{"usable": a.Usable, "encrypted": a.Encrypted, "queued": a.Queued,
		"queued_bytes": a.QueuedBytes}
	if a.LastWrittenSeq != nil {
		audit["last_written_seq"] = *a.LastWrittenSeq
	}
	if a.LastDeliveredSeq != nil {
		audit["last_delivered_seq"], audit["last_delivered_ts"] = *a.LastDeliveredSeq, *a.LastDeliveredTS
	}
	return map[string]any{"target_set": a.TargetSet, "transport": a.Transport, "encrypted": a.Encrypted,
		"state": s.state, "log": logPath, "audit": audit}
}
