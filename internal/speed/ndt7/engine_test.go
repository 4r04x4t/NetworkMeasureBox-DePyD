//go:build !router

package ndt7

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nmb/internal/speed"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func writeServerFrame(w io.Writer, op byte, payload []byte) error {
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n <= 125:
		hdr = append(hdr, byte(n))
	default:
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		hdr = append(hdr, 126, b[0], b[1])
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readClientFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := int(hdr[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		_, _ = io.ReadFull(r, b[:])
		n = int(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		_, _ = io.ReadFull(r, b[:])
		n = int(binary.BigEndian.Uint64(b[:]))
	}
	var mask [4]byte
	_, _ = io.ReadFull(r, mask[:])
	p := make([]byte, n)
	_, err := io.ReadFull(r, p)
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return hdr[0] & 0x0F, p, err
}

func upgradeWS(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.ReadWriter, bool) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, false
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, false
	}
	acc := wsAccept(r.Header.Get("Sec-WebSocket-Key"))
	_, _ = io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+acc+"\r\nSec-WebSocket-Protocol: "+wsSubprotocol+"\r\n\r\n")
	_ = rw.Flush()
	return c, rw, true
}

func newFakeNDT7Server(t *testing.T, clk *tclock.FakeClock) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/nearest/ndt/ndt7":
			wsBase := "wss://" + r.Host
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{{
					"machine":  "ndt-test-1.example",
					"location": map[string]string{"city": "Vienna", "country": "AT"},
					"urls": map[string]string{
						urlDownKey: wsBase + "/ndt/v7/download",
						urlUpKey:   wsBase + "/ndt/v7/upload",
					},
				}},
			})
		case "/ndt/v7/download":
			c, rw, ok := upgradeWS(w, r)
			if !ok {
				return
			}
			defer func() { _ = c.Close() }()
			msg := `{"AppInfo":{"ElapsedTime":1000000,"NumBytes":12500000},"TCPInfo":{"MinRTT":8500,"BytesSent":1000,"BytesRetrans":2}}`
			_ = writeServerFrame(rw, opText, []byte(msg))
			_ = writeServerFrame(rw, opBin, make([]byte, 4096))
			clk.Advance(100 * time.Millisecond)
			_ = writeServerFrame(rw, opClose, nil)
			_ = rw.Flush()
		case "/ndt/v7/upload":
			serveNDT7Upload(w, r, clk)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serveNDT7Upload(w http.ResponseWriter, r *http.Request, clk *tclock.FakeClock) {
	c, rw, ok := upgradeWS(w, r)
	if !ok {
		return
	}
	defer func() { _ = c.Close() }()
	for {
		if _, _, err := readClientFrame(rw.Reader); err != nil {
			break
		}
		clk.Advance(100 * time.Millisecond)
	}
}

type clkConn struct {
	net.Conn
	clk *tclock.FakeClock
}

func (c clkConn) Write(p []byte) (int, error) {
	c.clk.Advance(10 * time.Millisecond)
	return c.Conn.Write(p)
}

func TestNDT7DownloadAndUpload(t *testing.T) {
	clk := tclock.New(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC), nil)
	srv := newFakeNDT7Server(t, clk)
	eng, err := New(Deps{
		Random:    func(b []byte) error { _, err := rand.Read(b); return err },
		UserAgent: "NetworkMeasureBox/test",
		LocateURL: srv.URL + "/v2/nearest/ndt/ndt7",
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- local httptest TLS server
	})
	if err != nil {
		t.Fatal(err)
	}
	var meter speed.Meter
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return clkConn{Conn: c, clk: clk}, nil
	}
	res, err := eng.Run(t.Context(), speed.Request{
		Dial:   dial,
		Clock:  clk,
		Budget: speed.Budget{Decided: true, MaxBytes: 512 << 10},
		Meter:  &meter,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Down == nil || !res.Down.Measured || res.DownBps == nil || *res.DownBps != 100_000_000 {
		t.Fatalf("download: down=%+v bps=%v reason=%s", res.Down, res.DownBps, res.Reason)
	}
	if res.UpLoadedMs == nil || *res.UpLoadedMs != 8.5 {
		t.Fatalf("upLoadedMs=%v", res.UpLoadedMs)
	}
	if res.Up == nil || !res.Up.Measured || res.Usage.BytesUp == 0 {
		t.Fatalf("upload: up=%+v usage=%+v", res.Up, res.Usage)
	}
	if len(res.RawJSON) == 0 {
		t.Fatalf("expected RawJSON")
	}
}
