//go:build !router

package capture

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"
)

const id1, id2 = "0123456789abcdef", "fedcba9876543210"

func TestParseWantRefusals(t *testing.T) {
	good := `{"id":"` + id1 + `","action":"start","iface":"eth1","secs":120,"host":"192.0.2.1","port":443,"proto":"tcp"}`
	if _, err := ParseWant([]byte(good)); err != nil {
		t.Fatalf("good request refused: %v", err)
	}
	if _, err := ParseWant([]byte(`{"id":"` + id1 + `","action":"stop"}`)); err != nil {
		t.Fatal(err)
	}
	bad := []string{
		``, `[]`, `{"id":"x","action":"stop"}`,
		`{"id":"` + id1 + `","action":"stop","iface":"eth1"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":121}`, // over the time limit
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":0}`,
		`{"id":"` + id1 + `","action":"start","iface":"../x","secs":5}`,
		`{"id":"` + id1 + `","action":"start","iface":"a b","secs":5}`,
		`{"id":"` + id1 + `","action":"start","iface":"averyveryverylongname","secs":5}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"filter":"tcp port 22"}`, // no BPF text
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"proto":"sctp"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"proto":"icmp","port":1}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"port":70000}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"host":"192.0.2.001"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"host":"fe80::1%eth1"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"host":"example.org"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5}{}`,
		`{"id":"` + id1 + `","action":"shell"}`,
		`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"host":"` + strings.Repeat("1", WantMax) + `"}`,
	}
	for _, b := range bad {
		if _, err := ParseWant([]byte(b)); !errors.Is(err, ErrWant) {
			t.Errorf("taken: %s", b)
		}
	}
}

func ipv4(proto byte, src, dst [4]byte, sport, dport uint16) []byte {
	b := make([]byte, 28)
	b[0], b[9] = 0x45, proto
	copy(b[12:], src[:])
	copy(b[16:], dst[:])
	binary.BigEndian.PutUint16(b[20:], sport)
	binary.BigEndian.PutUint16(b[22:], dport)
	return b
}

func ipv6(proto byte, src, dst netip.Addr, sport, dport uint16) []byte {
	b := make([]byte, 48)
	b[0], b[6] = 0x60, proto
	s, d := src.As16(), dst.As16()
	copy(b[8:], s[:])
	copy(b[24:], d[:])
	binary.BigEndian.PutUint16(b[40:], sport)
	binary.BigEndian.PutUint16(b[42:], dport)
	return b
}

func TestFilterMatch(t *testing.T) {
	a, b := [4]byte{192, 0, 2, 1}, [4]byte{198, 51, 100, 7}
	tcp := Parse(etherIPv4, ipv4(ipTCP, a, b, 40000, 443))
	udp := Parse(etherIPv4, ipv4(ipUDP, b, a, 53, 5353))
	icmp := Parse(etherIPv4, ipv4(ipICMP, a, b, 0, 0))
	v6 := Parse(etherIPv6, ipv6(ipUDP, netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8::2"), 123, 123))
	arp := Parse(etherARP, make([]byte, 28))
	frag := ipv4(ipTCP, a, b, 1, 443)
	frag[7] = 1 // a later fragment: no ports
	cases := []struct {
		host  string
		port  int
		proto string
		p     Packet
		want  bool
	}{
		{"", 0, "", arp, true},
		{"192.0.2.1", 0, "", tcp, true},
		{"192.0.2.1", 0, "", udp, true},
		{"192.0.2.9", 0, "", tcp, false},
		{"192.0.2.1", 0, "", arp, false},
		{"", 443, "", tcp, true},
		{"", 443, "", udp, false},
		{"", 53, "udp", udp, true},
		{"", 53, "tcp", udp, false},
		{"", 0, "icmp", icmp, true},
		{"", 0, "icmp", tcp, false},
		{"2001:db8::2", 123, "udp", v6, true},
		{"", 443, "", Parse(etherIPv4, frag), false},
	}
	for i, c := range cases {
		f, err := NewFilter(c.host, c.port, c.proto)
		if err != nil {
			t.Fatal(err)
		}
		if got := f.Match(c.p); got != c.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
	if tcp.Class != ClassTCP || udp.Class != ClassUDP || icmp.Class != ClassICMP || arp.Class != ClassARP || v6.Class != ClassUDP {
		t.Error("classes")
	}
	if Parse(etherIPv4, []byte{0x45}).Class != ClassOther {
		t.Error("a cut header must be other")
	}
}

func TestPcapHeaderAndRecord(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewPcapWriter(&buf, 1000)
	if err != nil {
		t.Fatal(err)
	}
	m := Meta{PktType: 4, HAType: 1, Ether: etherIPv4, Addr: []byte{1, 2, 3, 4, 5, 6}, Orig: 100}
	if err := w.Write(time.Unix(7, 8000), m, []byte{0x45, 0}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	checkPcapHeaders(t, b)
	if int64(len(b)) != w.Size() {
		t.Fatal("size")
	}
	if err := w.Write(time.Unix(7, 0), m, make([]byte, 1000)); !errors.Is(err, ErrFull) || int64(buf.Len()) != w.Size() {
		t.Fatal("over the limit must write nothing")
	}
}

// checkPcapHeaders: the file header (magic, SLL link, the record's time and lengths) and the
// SLL header of the first record.
func checkPcapHeaders(t *testing.T, b []byte) {
	t.Helper()
	le := binary.LittleEndian
	if le.Uint32(b) != pcapMagic || le.Uint32(b[20:]) != linkSLL || le.Uint32(b[24:]) != 7 || le.Uint32(b[28:]) != 8 ||
		le.Uint32(b[32:]) != 18 || le.Uint32(b[36:]) != 116 {
		t.Fatalf("header % x", b[:40])
	}
	s := b[40:56]
	if binary.BigEndian.Uint16(s) != 4 || binary.BigEndian.Uint16(s[2:]) != 1 || binary.BigEndian.Uint16(s[4:]) != 6 ||
		binary.BigEndian.Uint16(s[14:]) != etherIPv4 {
		t.Fatalf("sll % x", s)
	}
}

// fakeClock advances by step on every read.
type fakeClock struct {
	t    time.Time
	step time.Duration
}

func (c *fakeClock) now() time.Time {
	c.t = c.t.Add(c.step)
	if c.t.After(time.Unix(1_000_000, 0).Add(time.Hour)) {
		panic("the capture ran past every limit")
	}
	return c.t
}

type fakeSource struct {
	pkts   [][]byte
	ether  uint16
	i      int
	closed bool
}

func (s *fakeSource) Read(buf []byte) (int, Meta, error) {
	if s.i >= len(s.pkts) {
		return 0, Meta{}, ErrTimeout
	}
	p := s.pkts[s.i%len(s.pkts)]
	s.i++
	return copy(buf, p), Meta{Ether: s.ether, Orig: len(p)}, nil
}
func (s *fakeSource) Close() error { s.closed = true; return nil }

type sink struct {
	bytes.Buffer
	closed bool
}

func (s *sink) Close() error { s.closed = true; return nil }

// Write refuses past the limit, so a capture that would not stop fails at once.
func (s *sink) Write(p []byte) (int, error) {
	if s.Len()+len(p) > MaxBytes {
		return 0, errors.New("past the limit")
	}
	return s.Buffer.Write(p)
}

type world struct {
	clk       *fakeClock
	src       *fakeSource
	out       *sink
	published []Status
	removed   int
	stop      bool
}

func newWorld(pkts [][]byte) *world {
	return &world{clk: &fakeClock{t: time.Unix(1_000_000, 0), step: 10 * time.Millisecond},
		src: &fakeSource{pkts: pkts, ether: etherIPv4}, out: &sink{}}
}

func (w *world) deps() Deps {
	return Deps{Links: func() []string { return []string{"eth1"} },
		Open:    func(string) (Source, error) { return w.src, nil },
		Create:  func() (io.WriteCloser, error) { return w.out, nil },
		Remove:  func() { w.removed++ },
		Publish: func(s Status) error { w.published = append(w.published, s); return nil },
		Stopped: func(string) bool { return w.stop },
		Now:     w.clk.now}
}

func start(secs int) Want { return Want{ID: id1, Action: ActStart, Iface: "eth1", Secs: secs} }

func TestRunTimeLimitAndLiveStats(t *testing.T) {
	a, b := [4]byte{192, 0, 2, 1}, [4]byte{198, 51, 100, 7}
	w := newWorld([][]byte{ipv4(ipTCP, a, b, 1, 2), ipv4(ipUDP, a, b, 1, 2), ipv4(ipUDP, a, b, 1, 2)})
	st := Run(w.deps(), start(2))
	if st.State != StDone || st.End != EndTime || st.Packets != 3 || st.Classes[ClassUDP].Packets != 2 || st.Classes[ClassTCP].Bytes != 28 {
		t.Fatalf("%+v", st)
	}
	if !w.src.closed || !w.out.closed || st.Size != int64(w.out.Len()) {
		t.Fatal("socket and file must be closed; size as written")
	}
	if len(w.published) < 3 || w.published[1].State != StRunning {
		t.Fatalf("live status not published: %d", len(w.published))
	}
	if d := w.clk.t.Sub(time.Unix(1_000_000, 0)); d > 2*time.Second+50*time.Millisecond {
		t.Fatalf("ran %v for 2 s", d)
	}
}

func TestRunSizeLimit(t *testing.T) {
	big := make([]byte, pcapSnap)
	big[0] = 0x45
	w := newWorld(nil)
	w.src.pkts = [][]byte{big}
	w.src.ether = 0
	src := &endless{p: big}
	d := w.deps()
	d.Open = func(string) (Source, error) { return src, nil }
	w.clk.step = time.Microsecond
	st := Run(d, start(MaxSecs))
	if st.State != StDone || st.End != EndSize || w.out.Len() > MaxBytes || st.Size != int64(w.out.Len()) {
		t.Fatalf("%+v len %d", st, w.out.Len())
	}
}

type endless struct{ p []byte }

func (e *endless) Read(buf []byte) (int, Meta, error) {
	return copy(buf, e.p), Meta{Orig: len(e.p)}, nil
}
func (e *endless) Close() error { return nil }

func TestRunStopAndRefusals(t *testing.T) {
	w := newWorld(nil)
	w.stop = true
	if st := Run(w.deps(), start(60)); st.End != EndStopped {
		t.Fatalf("stop: %+v", st)
	}
	w = newWorld(nil)
	bad := start(5)
	bad.Iface = "eth9" // not one of the box's links
	if st := Run(w.deps(), bad); st.State != StRefused || st.Reason != ReasonNoLink || w.removed != 0 {
		t.Fatalf("no link: %+v", st)
	}
	d := w.deps()
	d.Open = func(string) (Source, error) { return nil, errors.New("EPERM") }
	if st := Run(d, start(5)); st.State != StFailed || st.Reason != ReasonOpen {
		t.Fatalf("open: %+v", st)
	}
	d = w.deps()
	d.Open = func(string) (Source, error) { return &failing{}, nil }
	if st := Run(d, start(5)); st.State != StFailed || st.Reason != ReasonRead || w.removed != 1 || st.Size != 0 {
		t.Fatalf("read: %+v", st)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, Meta, error) { return 0, Meta{}, errors.New("ENETDOWN") }
func (failing) Close() error                   { return nil }

func TestHelperOnceRunsEachRequestOnce(t *testing.T) {
	f := Folder{Path: t.TempDir()}
	clk := &fakeClock{t: time.Unix(1_000_000, 0), step: 100 * time.Millisecond}
	opened := 0
	h := Helper{F: f, Links: func() []string { return []string{"eth1"} }, Now: clk.now,
		Open: func(string) (Source, error) { opened++; return &fakeSource{}, nil }}
	if _, ran := h.Once(); ran {
		t.Fatal("no request: nothing to run")
	}
	b, _ := json.Marshal(start(1))
	if err := f.WriteAtomic(WantName, b); err != nil {
		t.Fatal(err)
	}
	if st, ran := h.Once(); !ran || st.State != StDone {
		t.Fatalf("%+v", st)
	}
	if _, ran := h.Once(); ran || opened != 1 {
		t.Fatal("the same request must not run twice")
	}
	if st, err := f.ReadStatus(); err != nil || st.ID != id1 {
		t.Fatalf("status %+v %v", st, err)
	}
	if _, ok := f.ModTime(PcapName); !ok {
		t.Fatal("no pcap")
	}
	_ = f.WriteAtomic(WantName, []byte(`{"id":"`+id2+`","action":"stop"}`))
	if _, ran := h.Once(); ran {
		t.Fatal("a stop starts nothing")
	}
	_ = f.WriteAtomic(WantName, []byte(`{"id":"`+id2+`","action":"start","iface":"eth1","secs":1,"bpf":"x"}`))
	if st, ran := h.Once(); !ran || st.State != StRefused || st.Reason != ReasonBadRequest {
		t.Fatalf("bad request: %+v", st)
	}
}

func TestSweepAfterAnHour(t *testing.T) {
	f := Folder{Path: t.TempDir()}
	w, _ := f.Create(PcapName)
	_ = w.Close()
	mt, _ := f.ModTime(PcapName)
	if left := f.Sweep(mt.Add(59 * time.Minute)); left <= 0 {
		t.Fatal("a fresh file must stay")
	}
	if left := f.Sweep(mt.Add(Keep)); left != 0 {
		t.Fatal("left")
	}
	if _, ok := f.ModTime(PcapName); ok {
		t.Fatal("a file of an hour must be deleted")
	}
}

func FuzzParseWant(f *testing.F) {
	f.Add([]byte(`{"id":"` + id1 + `","action":"start","iface":"eth1","secs":5,"port":53,"proto":"udp"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err == nil && (w.Secs > MaxSecs || w.Action == ActStart && !IfnameOK(w.Iface)) {
			t.Fatalf("taken %+v", w)
		}
	})
}

func FuzzParsePacket(f *testing.F) {
	f.Add(uint16(etherIPv4), ipv4(ipTCP, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2))
	f.Add(uint16(etherIPv6), make([]byte, 48))
	f.Fuzz(func(t *testing.T, e uint16, b []byte) {
		_ = Parse(e, b)
	})
}
