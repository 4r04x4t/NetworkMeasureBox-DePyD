//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netd/firewall"
	"nmb/internal/statefile/strictjson"
)

// floodConfig turns the [firewall] flood keys into the firewall's bounds (SEC-FLOOD).
func floodConfig(f speedconf.Flood) firewall.FloodConfig {
	return firewall.FloodConfig{Router: f.Protect, HostFilter: f.HostFilter, SynPerSource: f.SynPerSource,
		SynTotal: f.SynTotal, EchoRate: f.EchoRate, ConnsPerSource: f.ConnsPerSrc}
}

// noteFlood logs the event possible_flood once when the alert rises, and its end; never a
// packet, an address or a counter per packet.
func (l *Loop) noteFlood(f *firewall.FloodStatus) {
	on := f != nil && f.Alert
	if on == l.floodAlert {
		return
	}
	l.floodAlert = on
	if on {
		l.log("netd_possible_flood")
		return
	}
	l.log("netd_possible_flood_over")
}

// The owner's flood settings from the network page (firewall.flood.set): nmbd's owner-only
// page sends the whole set; netd checks the ranges, keeps it in FloodFile (root only) and
// steps the firewall at once. Present, the file is used over [firewall]'s keys in nmb.conf.
const (
	OpFloodSet   = "firewall.flood.set"
	FloodFile    = "/var/lib/nmb-netd/flood.json"
	floodFileMax = 1 << 10
)

// FloodRequest is the page's whole set.
type FloodRequest struct {
	Op             string `json:"op"`
	Protect        bool   `json:"flood_protect"`
	HostFilter     bool   `json:"host_filter"`
	SynPerSource   uint32 `json:"syn_per_source"`
	SynTotal       uint32 `json:"syn_total"`
	EchoRate       uint32 `json:"echo_per_second"`
	ConnsPerSource uint32 `json:"forward_conns_per_source"`
}

// FloodReply answers the verb.
type FloodReply struct {
	Applied bool   `json:"applied"`
	Code    string `json:"reason,omitempty"`
}

// floodRanges are the keys' ranges (spec/config/keys.json firewall.*).
func (r FloodRequest) valid() bool {
	in := func(v uint32, lo, hi uint32) bool { return v >= lo && v <= hi }
	return in(r.SynPerSource, 10, 100000) && in(r.SynTotal, 100, 1000000) && in(r.EchoRate, 1, 10000) &&
		in(r.ConnsPerSource, 10, 100000)
}

func (r FloodRequest) flood() speedconf.Flood {
	return speedconf.Flood{Protect: r.Protect, HostFilter: r.HostFilter, SynPerSource: r.SynPerSource, SynTotal: r.SynTotal,
		EchoRate: r.EchoRate, ConnsPerSrc: r.ConnsPerSource}
}

// floodSettings is the flood set of this step: the page's file when it reads, else nmb.conf.
func floodSettings(file string, conf func() speedconf.Flood) firewall.FloodConfig {
	if b := readSmallMax(file, floodFileMax); len(b) > 0 {
		var r FloodRequest
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if strictjson.Check(b, strictjson.DefaultDepth) == nil && d.Decode(&r) == nil && r.valid() {
			return floodConfig(r.flood())
		}
	}
	return floodConfig(conf())
}

// FloodSet checks and keeps the set, then asks the loop for a step.
func (l *Loop) FloodSet(_ context.Context, r FloodRequest) FloodReply {
	if l.Firewall == nil {
		return FloodReply{Code: CodeUnsupported}
	}
	if !r.valid() {
		return FloodReply{Code: "invalid"}
	}
	r.Op = ""
	b, _ := json.Marshal(r) // plain types
	if l.FloodFile == "" || writeAtomic(l.FloodFile, b) != nil {
		return FloodReply{Code: CodeSave}
	}
	l.nudge()
	return FloodReply{Applied: true}
}

func writeAtomic(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// nudge asks the loop for a step soon (never blocks).
func (l *Loop) nudge() {
	select {
	case l.nudges() <- struct{}{}:
	default:
	}
}

func (l *Loop) nudges() chan struct{} {
	l.nudgeOnce.Do(func() { l.nudgeCh = make(chan struct{}, 1) })
	return l.nudgeCh
}

// floodVerb reads one strict FloodRequest line.
func (s *Server) floodVerb(line []byte) []byte {
	var r FloodRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Flood == nil || strictjson.Check(line, strictjson.DefaultDepth) != nil || d.Decode(&r) != nil || d.More() || r.Op != OpFloodSet {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), fwdBound)
	defer cancel()
	b, _ := json.Marshal(s.Flood(ctx, r)) // plain types
	return b
}

// CallFlood sends firewall.flood.set and reads netd's answer.
func CallFlood(ctx context.Context, dial Dial, clk clock.Clock, r FloodRequest) (FloodReply, error) {
	r.Op = OpFloodSet
	c, err := dial(ctx)
	if err != nil {
		return FloodReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(fwdBound + ioBound))
	b, err := json.Marshal(r)
	if err != nil {
		return FloodReply{}, err
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return FloodReply{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return FloodReply{}, err
	}
	var a struct {
		FloodReply
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return FloodReply{}, err
	}
	if a.Refused != "" {
		return FloodReply{}, ErrRefused
	}
	return a.FloodReply, nil
}
