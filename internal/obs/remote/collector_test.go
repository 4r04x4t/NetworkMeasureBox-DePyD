package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
)

// S-12d (brief S-13 7.1, T-CLI-30): the collector target against a scripted collector: what
// confirms a record, a gap resent from acked + 1, 409 and 507 as remote_lost, 404 as
// collector_no_logs, log lines that are dropped and counted, and the chain id.

const (
	cUID   = "nmb-abcd-efgh-jkmn"
	cChain = "00112233445566778899aabbccddeeff"
)

type sentBody struct {
	Kind     string   `json:"kind"`
	Chain    string   `json:"chain"`
	FirstSeq int64    `json:"first_seq"`
	Dropped  int64    `json:"dropped"`
	Lines    []string `json:"lines"`
	Share    bool     `json:"share_diagnostics"`
}

// script answers each post in turn (the last answer repeats) and keeps the bodies.
type script struct {
	mu      sync.Mutex
	answers []func(b sentBody) (int, string)
	bodies  []sentBody
}

func (s *script) post(_ context.Context, body []byte) (int, []byte, error) {
	var b sentBody
	if err := json.Unmarshal(body, &b); err != nil {
		return 0, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, b)
	a := s.answers[min(len(s.bodies), len(s.answers))-1]
	st, ans := a(b)
	return st, []byte(ans), nil
}

func (s *script) sent() []sentBody {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sentBody(nil), s.bodies...)
}

func ackAll(b sentBody) (int, string) {
	return 200, `{"ok": true, "acked": ` + itoa(b.FirstSeq+int64(len(b.Lines))-1) + `, "stored": 1}`
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func collectorSink(t *testing.T, sc *script) *Sink {
	t.Helper()
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindCollector}, Level: obslog.LevelDebug,
		Collector: &CollectorLink{Post: sc.post, BoxUID: cUID, Chain: func() string { return cChain }}})
	t.Cleanup(s.Close)
	return s
}

func rec(seq int64) []byte {
	return []byte(`{"seq":` + itoa(seq) + `,"ts":1800000000000,"action":"check","prev":"p","hash":"h"}`)
}

func until(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func delivered(s *Sink) int64 {
	f := s.AuditFacts()
	if f.LastDeliveredSeq == nil {
		return 0
	}
	return *f.LastDeliveredSeq
}

func TestCollectorConfirmsByAcked(t *testing.T) {
	sc := &script{answers: []func(sentBody) (int, string){ackAll}}
	s := collectorSink(t, sc)
	for seq := int64(1); seq <= 3; seq++ {
		if err := s.AuditEnqueue(seq, rec(seq), false); err != nil {
			t.Fatal(err)
		}
	}
	until(t, func() bool { return delivered(s) == 3 })
	for _, b := range sc.sent() {
		if b.Kind != "audit" || b.Chain != cChain || !b.Share || string(rec(b.FirstSeq)) != b.Lines[0] {
			t.Fatalf("body %+v", b)
		}
	}
	if f := s.AuditFacts(); !f.Usable || !f.Encrypted || f.Lost {
		t.Errorf("facts %+v", f)
	}
}

// An acked past the last record of the body confirms only up to that record.
func TestCollectorAckedNeverPastSent(t *testing.T) {
	sc := &script{answers: []func(sentBody) (int, string){
		func(sentBody) (int, string) { return 200, `{"ok": true, "acked": 100, "stored": 0}` },
	}}
	s := collectorSink(t, sc)
	_ = s.AuditEnqueue(1, rec(1), false)
	until(t, func() bool { return delivered(s) == 1 })
	_ = s.AuditEnqueue(2, rec(2), false)
	until(t, func() bool { return len(sc.sent()) >= 2 })
	if got := sc.sent()[1]; got.FirstSeq != 2 {
		t.Fatalf("record 2 was not sent: %+v", got)
	}
}

func TestCollectorGapResends(t *testing.T) {
	sc := &script{answers: []func(sentBody) (int, string){
		ackAll,
		func(sentBody) (int, string) { return 400, `{"ok": false, "error": "sequence gap", "acked": 1}` },
		ackAll,
	}}
	s := collectorSink(t, sc)
	_ = s.AuditEnqueue(1, rec(1), false)
	until(t, func() bool { return delivered(s) == 1 })
	_ = s.AuditEnqueue(2, rec(2), false)
	until(t, func() bool { return delivered(s) == 2 })
	if n := len(sc.sent()); n != 3 || sc.sent()[2].FirstSeq != 2 {
		t.Fatalf("bodies %+v", sc.sent())
	}
	// a gap the queue cannot fill: remote_lost
	sc2 := &script{answers: []func(sentBody) (int, string){
		func(sentBody) (int, string) { return 400, `{"ok": false, "error": "sequence gap", "acked": 3}` },
	}}
	s2 := collectorSink(t, sc2)
	_ = s2.AuditEnqueue(7, rec(7), false)
	until(t, func() bool { return s2.AuditFacts().Lost })
}

func TestCollectorRefusalsEndTheStream(t *testing.T) {
	for _, ans := range []struct {
		status int
		body   string
	}{{409, `{"ok": false, "error": "audit conflict", "acked": 9}`}, {507, `{"ok": false, "error": "audit full"}`}} {
		sc := &script{answers: []func(sentBody) (int, string){func(sentBody) (int, string) { return ans.status, ans.body }}}
		s := collectorSink(t, sc)
		_ = s.AuditEnqueue(1, rec(1), false)
		until(t, func() bool { return s.AuditFacts().Lost })
		if delivered(s) != 0 || s.Details().(map[string]any)["state"] != StateRemoteLost {
			t.Fatalf("%d: confirmed or wrong state", ans.status)
		}
		time.Sleep(20 * time.Millisecond)
		if n := len(sc.sent()); n != 1 {
			t.Fatalf("%d: the lost stream was sent again (%d)", ans.status, n)
		}
	}
}

// Log lines: sent with the sender's counter; a refused batch is dropped and its count is told
// with the next batch; a 404 stops the log path.
func TestCollectorLogLines(t *testing.T) {
	sc := &script{answers: []func(sentBody) (int, string){
		func(sentBody) (int, string) { return 503, `{"ok": false, "error": "busy, try later"}` },
		ackAll,
		func(sentBody) (int, string) { return 404, "not found\n" },
	}}
	s := collectorSink(t, sc)
	line := func(m string) obslog.RemoteLine {
		return obslog.RemoteLine{Line: []byte(`{"level":"info","msg":"` + m + `"}` + "\n"), Level: obslog.LevelInfo}
	}
	s.Offer(line("a"))
	until(t, func() bool { return len(sc.sent()) == 1 })
	// the retry timer may be set after a single Advance (seen under qemu-user, RTFINAL): advance
	// until the second batch went
	clk := s.o.Clock.(interface{ Advance(time.Duration) })
	clk.Advance(2 * time.Second)
	s.Offer(line("b"))
	until(t, func() bool {
		if len(sc.sent()) == 2 {
			return true
		}
		clk.Advance(2 * time.Second)
		return false
	})
	b := sc.sent()[1]
	if b.Kind != "log" || b.FirstSeq != 2 || b.Dropped != 1 || b.Lines[0] != `{"level":"info","msg":"b"}` {
		t.Fatalf("second batch %+v", b)
	}
	s.Offer(line("c"))
	until(t, func() bool { return s.Details().(map[string]any)["state"] == StateCollectorNoLogs })
	s.Offer(line("d"))
	if q := s.Details().(map[string]any)["log"].(map[string]any)["queued"]; q != 0 {
		t.Fatalf("queued after 404: %v", q)
	}
}

func TestCollectorLinkAndChain(t *testing.T) {
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindCollector}})
	defer s.Close()
	if s.Details().(map[string]any)["state"] != StateTargetInvalid {
		t.Error("a collector target without a link is usable")
	}
	bad := New(Options{Clock: newClock(), Target: Target{Kind: KindCollector},
		Collector: &CollectorLink{Post: (&script{}).post, BoxUID: cUID, Chain: func() string { return "XYZ" }}})
	defer bad.Close()
	if err := bad.AuditEnqueue(1, rec(1), false); !errors.Is(err, ErrAuditInvalid) {
		t.Errorf("a record with an invalid chain id: %v", err)
	}
	id, err := NewAuditChainID(bytes.NewReader(bytes.Repeat([]byte{0xab}, 16)))
	if err != nil || id != strings.Repeat("ab", 16) {
		t.Errorf("chain id %q %v", id, err)
	}
	if _, err := NewAuditChainID(bytes.NewReader(nil)); err == nil {
		t.Error("a chain id from no randomness")
	}
}
