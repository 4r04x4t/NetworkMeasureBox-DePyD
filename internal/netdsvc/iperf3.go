//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"

	"nmb/internal/clock"
	"nmb/internal/statefile/strictjson"
)

// The box's own iPerf3 server (package G3c): nmb-iperf3 tells netd whether it is on with
// firewall.iperf3.set; netd keeps that in a file of its own (root only) and steps the firewall,
// which then opens TCP 5201 on the owner's links (firewall/iperf3.go). nmb-iperf3's uid may
// send this verb and nothing else.
const (
	OpIperf3Set    = "firewall.iperf3.set"
	Iperf3File     = "/var/lib/nmb-netd/iperf3.json"
	iperf3FileMax  = 256
	iperf3FileForm = "nmb-netd-iperf3/1"
)

// Iperf3Request is the server's state.
type Iperf3Request struct {
	Op   string `json:"op"`
	Open bool   `json:"open"`
}

// Iperf3Reply answers the verb: the state is kept and a firewall step is asked; Enforce is whether netd's
// firewall enforces at all (off: nothing of NMB's filters the port).
type Iperf3Reply struct {
	Applied bool   `json:"applied"`
	Code    string `json:"reason,omitempty"`
	Open    bool   `json:"open"`
	Enforce bool   `json:"enforce"`
}

type iperf3File struct {
	Format string `json:"format"`
	Open   bool   `json:"open"`
}

// iperf3Open reads the kept state; a missing or unreadable file is closed.
func iperf3Open(path string) bool {
	b := readSmallMax(path, iperf3FileMax)
	var f iperf3File
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if len(b) == 0 || strictjson.Check(b, strictjson.DefaultDepth) != nil || d.Decode(&f) != nil || f.Format != iperf3FileForm {
		return false
	}
	return f.Open
}

// Iperf3Set keeps the state (written only when it changes) and asks the loop for a step.
func (l *Loop) Iperf3Set(_ context.Context, r Iperf3Request) Iperf3Reply {
	if l.Firewall == nil {
		return Iperf3Reply{Code: CodeUnsupported}
	}
	if l.Iperf3File == "" {
		return Iperf3Reply{Code: CodeSave}
	}
	if iperf3Open(l.Iperf3File) != r.Open {
		b, _ := json.Marshal(iperf3File{Format: iperf3FileForm, Open: r.Open}) // plain types
		if writeAtomic(l.Iperf3File, b) != nil {
			return Iperf3Reply{Code: CodeSave}
		}
		l.nudge()
	}
	return Iperf3Reply{Applied: true, Open: r.Open, Enforce: l.Firewall.Status().Enforce}
}

// iperf3Verb reads one strict Iperf3Request line.
func (s *Server) iperf3Verb(line []byte) []byte {
	var r Iperf3Request
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Iperf3 == nil || strictjson.Check(line, strictjson.DefaultDepth) != nil || d.Decode(&r) != nil || d.More() || r.Op != OpIperf3Set {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), ioBound)
	defer cancel()
	b, _ := json.Marshal(s.Iperf3(ctx, r)) // plain types
	return b
}

// CallIperf3 sends firewall.iperf3.set and reads netd's answer.
func CallIperf3(ctx context.Context, dial Dial, clk clock.Clock, open bool) (Iperf3Reply, error) {
	req, _ := json.Marshal(Iperf3Request{Op: OpIperf3Set, Open: open}) // plain types
	var a Iperf3Reply
	err := exchange(ctx, dial, clk, ioBound, req, &a)
	return a, err
}
