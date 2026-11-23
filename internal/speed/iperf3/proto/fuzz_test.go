package proto

import (
	"bytes"
	"testing"
)

// resultSeeds are result objects in the forms upstream 3.16-3.22 writes them (S-04 of brief
// M-09) and the hostile forms of brief M-09 9.
func resultSeeds() []string {
	return []string{
		`{"cpu_util_total":1.2,"cpu_util_user":0.5,"cpu_util_system":0.7,"sender_has_retransmits":1,"congestion_used":"cubic","streams":[{"id":1,"bytes":12500000000,"retransmits":9,"jitter":0,"errors":0,"omitted_errors":0,"packets":0,"omitted_packets":0,"start_time":0,"end_time":10.000041}]}`,
		`{"cpu_util_total":0,"cpu_util_user":0,"cpu_util_system":0,"sender_has_retransmits":-1,"streams":[{"id":1,"bytes":1,"retransmits":-1,"jitter":0,"errors":0,"packets":0},{"id":3,"bytes":2,"retransmits":-1,"jitter":0,"errors":0,"packets":0}]}`,
		`{"streams":null}`,
		`{"cpu_util_total":"x"}`,
		`[{"id":1}]`,
		`{"cpu_util_total":1e999}`,
		``,
	}
}

// FuzzIperf3Results: the decoder of a server's results never panics, and what it accepts is in
// range: whole byte counts below 2^53, known ids each once, times ordered.
func FuzzIperf3Results(f *testing.F) {
	for _, s := range resultSeeds() {
		f.Add([]byte(s), uint8(1))
		f.Add([]byte(s), uint8(2))
	}
	f.Fuzz(func(t *testing.T, body []byte, n uint8) {
		ids := StreamIDs(int(n%8) + 1)
		r, err := DecodeResults(body, ids)
		if err != nil {
			return
		}
		if len(r.Streams) != len(ids) || r.SenderHasRetransmits < -1 || r.SenderHasRetransmits > 1 {
			t.Fatalf("accepted %+v for ids %v", r, ids)
		}
		seen := map[int]bool{}
		for _, s := range r.Streams {
			if seen[s.ID] || !containsInt(ids, s.ID) || s.Bytes > maxBytes || (s.HasTimes && s.EndTime < s.StartTime) {
				t.Fatalf("accepted stream %+v", s)
			}
			seen[s.ID] = true
		}
	})
}

// FuzzReadFrame: a frame is read only within its limit, and what is read is the body the
// header announced.
func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{0, 0, 0, 2, '{', '}'}, uint16(8))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff}, uint16(8))
	f.Add([]byte{0, 0, 0, 0}, uint16(8))
	f.Fuzz(func(t *testing.T, in []byte, limit uint16) {
		body, err := ReadFrame(bytes.NewReader(in), int(limit))
		if err != nil {
			return
		}
		if len(body) == 0 || len(body) > int(limit) || !bytes.Equal(body, in[4:4+len(body)]) {
			t.Fatalf("read %d bytes with limit %d from %x", len(body), limit, in)
		}
	})
}

// FuzzControlStream: reading state messages and error reports from any byte stream never
// panics and accepts only known states.
func FuzzControlStream(f *testing.F) {
	f.Add([]byte{9, 10, 1, 2, 13})
	f.Add([]byte{0xfe, 0, 0, 0, 37, 0, 0, 0, 0})
	f.Add([]byte{0xfe, 0, 0})
	f.Fuzz(func(t *testing.T, in []byte) {
		r := bytes.NewReader(in)
		for readOne(t, r) {
		}
	})
}

// readOne reads one message; false at the end of the stream or at a refused byte.
func readOne(t *testing.T, r *bytes.Reader) bool {
	s, err := ReadState(r)
	if err != nil {
		return false
	}
	if !s.Known() {
		t.Fatalf("unknown state %v accepted", s)
	}
	if s == ServerError {
		_, err = ReadServerError(r)
	}
	return err == nil
}
