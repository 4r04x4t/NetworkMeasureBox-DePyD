package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"nmb/internal/collector/wire"
)

// The collector target (package S-12d; brief S-13 7.1, B-1 accepted 2026-12-05; rule R-LOG):
// log lines and maintenance audit records go to the collector's POST /api/logs in batches. The
// log path keeps its bounded queue that never blocks and drops what the collector does not take
// (counted, and the count sent with the next batch). An audit record is confirmed only by a 200
// answer whose acked reaches its seq, and never past the last seq that body carried; a gap is
// resent from acked + 1. A 409, a 507 or a gap the queue cannot fill is remote_lost: the
// collector refuses the stream and P-05 ends maintenance mode. A collector without the route
// (404, a Python collector) is collector_no_logs: no log line is sent, and audit records stay
// unconfirmed, so maintenance mode refuses with maint_remote_unreachable.

// The states of the collector target.
const (
	StateCollectorNoLogs = "collector_no_logs"
	StateRemoteLost      = "remote_lost"
)

// CollectorPost sends one body to the collector's /api/logs with the box's token over verified
// TLS (internal/collector/client LogsPoster) and gives the status and the answer's body. Its
// error text is never shown.
type CollectorPost func(ctx context.Context, body []byte) (status int, answer []byte, err error)

// CollectorLink is what the collector target needs. P-10's wiring builds it only while rule
// R-LOG holds ([collector] enabled and share_diagnostics), and builds the sink again when it
// stops holding.
type CollectorLink struct {
	Post   CollectorPost
	BoxUID string
	// Chain is the id of the audit chain P-05 writes now (F-04c 3.8.2, B-1: 128 random bits
	// made when a chain starts, stored beside it; NewAuditChainID). It is read at each
	// AuditEnqueue, so a record keeps the chain it was written in.
	Chain func() string
}

// ErrCollectorLink is a collector target without a usable link.
var ErrCollectorLink = errors.New("remote: collector link missing or invalid")

// NewAuditChainID makes a chain id: 128 bits from r (crypto/rand.Reader when nil) as 32
// lower-case hex digits.
func NewAuditChainID(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	var b [wire.ChainIDLen / 2]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (l *CollectorLink) valid() bool {
	return l != nil && l.Post != nil && l.Chain != nil && wire.BoxUIDValid([]byte(l.BoxUID))
}

// logsBody is the body of /api/logs (brief 7.1).
type logsBody struct {
	Protocol int      `json:"protocol"`
	BoxUID   string   `json:"box_uid"`
	Share    bool     `json:"share_diagnostics"`
	Kind     string   `json:"kind"`
	Chain    string   `json:"chain,omitempty"`
	FirstSeq int64    `json:"first_seq"`
	Dropped  int64    `json:"dropped"`
	Lines    []string `json:"lines"`
}

// encodeBatch encodes the lines, halving them until the body fits the route's limit; n is how
// many were taken (0: not even one fits).
func encodeBatch(b logsBody) ([]byte, int, error) {
	for len(b.Lines) > 0 {
		out, err := json.Marshal(b)
		if err != nil {
			return nil, 0, err
		}
		if len(out) <= wire.MaxLogsBody {
			return out, len(b.Lines), nil
		}
		b.Lines = b.Lines[:len(b.Lines)/2]
	}
	return nil, 0, nil
}

// logsAnswer is what the box reads of an answer.
type logsAnswer struct {
	OK    bool   `json:"ok"`
	Acked *int64 `json:"acked"`
	Error string `json:"error"`
}

func readAnswer(body []byte) (logsAnswer, bool) {
	var a logsAnswer
	if err := json.Unmarshal(body, &a); err != nil || a.Acked == nil || *a.Acked < 0 {
		return logsAnswer{}, false
	}
	return a, true
}

// errAnswer is an answer the box cannot use: the round is retried after the backoff.
var errAnswer = errors.New("remote: collector answer not usable")

// runCollector is the writer of the collector target: audit records first, then log lines.
func (s *Sink) runCollector() {
	defer close(s.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-s.quit
		cancel()
	}()
	backoff := backoffMin
	for !s.stop.Load() {
		sent, err := s.collectorRound(ctx)
		switch {
		case err != nil:
			s.failed(err)
			if !s.sleep(backoff) {
				return
			}
			backoff = min(2*backoff, backoffMax)
		case sent:
			backoff = backoffMin
		default:
			s.waitWork()
		}
	}
}

// waitWork waits for new work, the sink's end, or (while audit records wait for a collector
// that has no route yet) the next probe.
func (s *Sink) waitWork() {
	s.mu.Lock()
	waiting := len(s.audit.items) > 0 && s.state == StateCollectorNoLogs
	s.mu.Unlock()
	if waiting {
		s.sleep(backoffMax)
		return
	}
	select {
	case <-s.wake:
	case <-s.quit:
	}
}

// collectorRound posts one batch: audit records while any wait and the stream is not lost,
// else log lines while the collector takes them. sent is false when there was nothing to send.
func (s *Sink) collectorRound(ctx context.Context) (bool, error) {
	s.mu.Lock()
	audit := len(s.audit.items) > 0 && s.state != StateRemoteLost
	logs := len(s.logQ.items) > 0 && s.state != StateCollectorNoLogs
	s.mu.Unlock()
	switch {
	case audit:
		return true, s.postAudit(ctx)
	case logs:
		return true, s.postLogs(ctx)
	}
	return false, nil
}

// auditBatch takes the head records of one chain in seq order, at most wire.MaxLogLines.
func (s *Sink) auditBatch() logsBody {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := s.audit.items[0]
	b := logsBody{Protocol: 1, BoxUID: s.o.Collector.BoxUID, Share: true, Kind: wire.LogKindAudit, Chain: head.chain,
		FirstSeq: head.seq}
	for i, it := range s.audit.items {
		if i == wire.MaxLogLines || it.chain != head.chain || it.seq != head.seq+int64(i) {
			break
		}
		b.Lines = append(b.Lines, string(it.frame))
	}
	return b
}

func (s *Sink) postAudit(ctx context.Context) error {
	b := s.auditBatch()
	body, n, err := encodeBatch(b)
	if err != nil || n == 0 {
		return errors.Join(ErrAuditInvalid, err)
	}
	status, ans, err := s.o.Collector.Post(ctx, body)
	if err != nil {
		return err
	}
	return s.auditAnswer(status, ans, b.FirstSeq+int64(n)-1)
}

// auditAnswer acts on the collector's answer to records up to lastSent.
func (s *Sink) auditAnswer(status int, body []byte, lastSent int64) error {
	a, ok := readAnswer(body)
	switch {
	case status == http.StatusOK && ok && a.OK && *a.Acked >= lastSent:
		s.confirmUpTo(lastSent)
		s.setState(StateUp)
		return nil
	case status == http.StatusBadRequest && ok && a.Error == wire.RefSequenceGap.Text():
		return s.gap(*a.Acked)
	case status == http.StatusConflict, status == http.StatusInsufficientStorage:
		s.setState(StateRemoteLost)
		return nil
	case status == http.StatusNotFound:
		s.noLogs()
		return nil
	}
	return errAnswer
}

// gap: the collector's stream ends at acked. Records after it are resent in the next round;
// when the queue no longer holds acked + 1 the stream cannot be completed: remote_lost.
func (s *Sink) gap(acked int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.audit.items) == 0 || s.audit.items[0].seq > acked+1 {
		s.state = StateRemoteLost
		return nil
	}
	for len(s.audit.items) > 0 && s.audit.items[0].seq <= acked {
		s.confirmHeadLocked()
	}
	return nil
}

func (s *Sink) confirmUpTo(seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.audit.items) > 0 && s.audit.items[0].seq <= seq {
		s.written, s.hasWrit = s.audit.items[0].seq, true
		s.confirmHeadLocked()
	}
}

// noLogs: the collector has no log route (a Python collector). Queued log lines are dropped
// and counted; audit records stay unconfirmed.
func (s *Sink) noLogs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = StateCollectorNoLogs
	s.logQ.dropped += int64(len(s.logQ.items))
	s.logQ.items, s.logQ.bytes = nil, 0
}

// postLogs sends the queued log lines; what the collector does not take is counted as dropped.
func (s *Sink) postLogs(ctx context.Context) error {
	s.mu.Lock()
	b := logsBody{Protocol: 1, BoxUID: s.o.Collector.BoxUID, Share: true, Kind: wire.LogKindLog,
		FirstSeq: s.logSeq + 1, Dropped: s.logQ.dropped - s.logDropSent}
	s.logDropSent = s.logQ.dropped
	for len(b.Lines) < wire.MaxLogLines {
		it, ok := s.logQ.pop()
		if !ok {
			break
		}
		b.Lines = append(b.Lines, string(it.frame))
	}
	s.logSeq += int64(len(b.Lines))
	s.mu.Unlock()
	body, n, err := encodeBatch(b)
	if err != nil || n == 0 {
		s.dropLogs(int64(len(b.Lines)))
		return err
	}
	s.dropLogs(int64(len(b.Lines) - n)) // a batch over the body limit loses its tail
	status, _, err := s.o.Collector.Post(ctx, body)
	if err == nil && status == http.StatusOK {
		s.mu.Lock()
		s.logLast, s.hasLog = s.o.Clock.Wall().UnixMilli(), true
		if s.state == StateConnecting {
			s.state = StateUp
		}
		s.mu.Unlock()
		return nil
	}
	s.dropLogs(int64(n))
	if err == nil && status == http.StatusNotFound {
		s.noLogs()
		return nil
	}
	if err == nil {
		err = errAnswer
	}
	return err
}

func (s *Sink) dropLogs(n int64) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.logQ.dropped += n
	s.mu.Unlock()
}
