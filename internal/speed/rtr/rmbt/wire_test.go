//go:build !router

package rmbt

import (
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// pipeConn is a net.Conn over a fixed input; writes are kept.
type pipeConn struct {
	in  io.Reader
	out bytes.Buffer
}

func (p *pipeConn) Read(b []byte) (int, error)     { return p.in.Read(b) }
func (p *pipeConn) Write(b []byte) (int, error)    { return p.out.Write(b) }
func (*pipeConn) Close() error                     { return nil }
func (*pipeConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (*pipeConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (*pipeConn) SetDeadline(time.Time) error      { return nil }
func (*pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (*pipeConn) SetWriteDeadline(time.Time) error { return nil }

// T-08-04 (REQ-RM-0062): the upgrade request in one write, the NUL after 101 skipped, the
// greeting, token and CHUNKSIZE; then GETCHUNKS as the specification's example.
func TestHandshakeWire(t *testing.T) {
	in := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: RMBT\r\n\r\n\x00RMBTv1.2.0\nACCEPT TOKEN QUIT\nOK\n" +
		"CHUNKSIZE 4096 4096 4194304\nACCEPT GETCHUNKS GETTIME PUT PUTNORESULT PING QUIT\n" +
		strings.Repeat("\x00", 4095) + "\xff" + "TIME 1234\n"
	p := &pipeConn{in: strings.NewReader(in)}
	c := NewConn(p)
	if err := c.Handshake(true, "rmbt.test", "NetworkMeasureBox/x", "tok_1_h"); err != nil {
		t.Fatal(err)
	}
	if c.Version != "1.2.0" || c.ChunkDefault != 4096 || c.ChunkMax != 4<<20 {
		t.Fatalf("%+v", c)
	}
	b, n, err := c.PretestDown(0, func() time.Duration { return time.Hour }, func(int) {})
	if err != nil || b.Bytes != 4096 || b.NS != 1234 || n != 1 {
		t.Fatalf("%+v %d %v", b, n, err)
	}
	want := "GET /rmbt HTTP/1.1\r\nHost: rmbt.test\r\nConnection: Upgrade\r\nUpgrade: RMBT\r\nRMBT-Version: 1.3.0\r\n" +
		"User-Agent: NetworkMeasureBox/x\r\n\r\nTOKEN tok_1_h\nGETCHUNKS 1 4096\nOK\n"
	if p.out.String() != want {
		t.Fatalf("wire %q", p.out.String())
	}
}

// T-08-17 (P2-P4, KF-0278): a line over 1024 bytes, a token refused, a 200 answer, a bad end
// byte all fail closed.
func TestHostileWire(t *testing.T) {
	cases := map[string]string{ // #nosec G101 -- test data, no real credential
		"long line": strings.Repeat("x", 1100) + "\n",
		"token":     "RMBTv1\nACCEPT TOKEN\nERR\n",
		"no accept": "RMBTv1\nOK\n",
		"chunksize": "RMBTv1\nACCEPT TOKEN\nOK\nCHUNKSIZE 5000000000\n",
	}
	for name, in := range cases {
		c := NewConn(&pipeConn{in: strings.NewReader(in)})
		if err := c.Handshake(false, "h", "ua", "t"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	c := NewConn(&pipeConn{in: strings.NewReader("HTTP/1.1 200 OK\r\n\r\n")})
	if err := c.Handshake(true, "h", "ua", "t"); err == nil {
		t.Error("200 to the upgrade accepted")
	}
	c = NewConn(&pipeConn{in: strings.NewReader(strings.Repeat("\x00", 4095) + "\x07")})
	if _, err := c.recvChunks(4096, nil); err == nil {
		t.Error("bad end byte accepted")
	}
}

// T-08-36 (REQ-PP-0033, -0084, REQ-RE-0193, REQ-RM-0025): the chunk reader and the upload
// writer allocate nothing per chunk.
func TestNoAllocPerChunk(t *testing.T) {
	chunk := bytes.Repeat([]byte{0}, 64<<10)
	stream := bytes.Repeat(chunk, 1000)
	stream[len(stream)-1] = 0xFF
	r := bytes.NewReader(stream)
	c := NewConn(&pipeConn{in: r})
	if a := testing.AllocsPerRun(3, func() {
		_, _ = r.Seek(0, io.SeekStart)
		if n, err := c.recvChunks(64<<10, nil); err != nil || n != int64(len(stream)) {
			t.Fatal(n, err)
		}
	}); a != 0 {
		t.Fatalf("reader allocs %v", a)
	}
	src, _ := NewSource(func(b []byte) error { return nil })
	w := NewConn(&discard{})
	if a := testing.AllocsPerRun(100, func() { _ = w.sendChunk(src, 64<<10, 0, nil) }); a != 0 {
		t.Fatalf("writer allocs %v", a)
	}
}

type discard struct{ pipeConn }

func (*discard) Write(b []byte) (int, error) { return len(b), nil }

func FuzzTimeLine(f *testing.F) {
	for _, s := range []string{"TIME 1", "TIME 12 BYTES 5", "TIME 0", "TIME -1", "TIME 99999999999999999999"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ts, b, err := ParseTimeLine([]byte(s))
		if err == nil && (ts <= 0 || b < -1) {
			t.Fatal("accepted a bad value")
		}
	})
}

func FuzzLineReader(f *testing.F) {
	f.Add([]byte("RMBTv1\r\nACCEPT TOKEN\n\x00OK\n"))
	f.Add(bytes.Repeat([]byte("x"), 3000))
	f.Fuzz(func(t *testing.T, in []byte) {
		c := NewConn(&pipeConn{in: bytes.NewReader(in)})
		for i := 0; i < 50; i++ {
			l, err := c.readLine()
			if err != nil {
				return
			}
			if len(l) > MaxLine {
				t.Fatal("line over the limit")
			}
		}
	})
}

func FuzzUpgradeResponse(f *testing.F) {
	f.Add([]byte("HTTP/1.1 101 X\r\nUpgrade: RMBT\r\n\r\n\x00RMBTv1\nACCEPT TOKEN\nOK\nCHUNKSIZE 4096\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		c := NewConn(&pipeConn{in: bytes.NewReader(in)})
		if c.Handshake(true, "h", "ua", "t") == nil && (c.ChunkDefault < MinChunk || c.ChunkMax > MaxChunk) {
			t.Fatal("chunk sizes out of bounds")
		}
	})
}

func FuzzChunkStream(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0xFF}, uint8(2))
	f.Fuzz(func(t *testing.T, in []byte, s uint8) {
		size := int(s) + 1
		c := NewConn(&pipeConn{in: bytes.NewReader(in)})
		n, err := c.recvChunks(size, nil)
		if err == nil && (n%int64(size) != 0 || n > int64(len(in))) {
			t.Fatal("count")
		}
	})
}
