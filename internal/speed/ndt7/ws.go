//go:build !router

// Package ndt7 implements the M-Lab NDT7 speed measurement engine over WebSocket
// (net.measurementlab.ndt.v7) bound to the measured link via speed.DialFunc.
package ndt7

import (
	"bufio"
	"context"
	"crypto/sha1" // #nosec G505 -- RFC 6455 Sec-WebSocket-Accept requires SHA-1
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	wsSubprotocol = "net.measurementlab.ndt.v7"
	wsGUID        = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	opCont        = 0x0
	opText        = 0x1
	opBin         = 0x2
	opClose       = 0x8
	opPing        = 0x9
	opPong        = 0xA
	maxWSFrame    = 4 << 20
)

type wsConn struct {
	c   net.Conn
	r   *bufio.Reader
	rnd func([]byte) error
}

func dialWS(ctx context.Context, rawURL, ua string, dial func(context.Context, string, string) (net.Conn, error), tlsCfg *tls.Config, rnd func([]byte) error) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	conn, err := dial(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "wss" {
		conn, err = wrapTLS(ctx, conn, u.Hostname(), tlsCfg)
		if err != nil {
			return nil, err
		}
	}
	w := &wsConn{c: conn, r: bufio.NewReaderSize(conn, 64<<10), rnd: rnd}
	if err := w.handshake(ctx, u, ua); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return w, nil
}

func wrapTLS(ctx context.Context, raw net.Conn, serverName string, cfg *tls.Config) (net.Conn, error) {
	c := cfg.Clone()
	if c == nil {
		c = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if c.ServerName == "" {
		c.ServerName = serverName
	}
	tc := tls.Client(raw, c)
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tc, nil
}

func (w *wsConn) handshake(ctx context.Context, u *url.URL, ua string) error {
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) > 0 {
		_ = w.c.SetDeadline(dl)
		defer func() { _ = w.c.SetDeadline(time.Time{}) }()
	}
	var keyBytes [16]byte
	if err := w.rnd(keyBytes[:]); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	path := u.RequestURI()
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: %s\r\n",
		path, u.Host, key, wsSubprotocol)
	if ua != "" {
		req += "User-Agent: " + ua + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(w.c, req); err != nil {
		return err
	}
	resp, err := http.ReadResponse(w.r, &http.Request{Method: http.MethodGet})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("ws status %d", resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		return errors.New("ws bad accept header")
	}
	return nil
}

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID)) // #nosec G401 -- RFC 6455 protocol requirement
	return base64.StdEncoding.EncodeToString(h[:])
}

func (w *wsConn) close() { _ = w.c.Close() }

func (w *wsConn) readFrame() (byte, []byte, error) {
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(w.r, hdr[:]); err != nil {
			return 0, nil, err
		}
		op := hdr[0] & 0x0F
		masked := hdr[1]&0x80 != 0
		n, err := w.readLen(uint64(hdr[1] & 0x7F))
		if err != nil {
			return 0, nil, err
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.r, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(w.r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case opPing:
			_ = w.writeFrame(opPong, payload)
		case opClose:
			return opClose, payload, io.EOF
		default:
			return op, payload, nil
		}
	}
}

func (w *wsConn) readLen(n uint64) (int, error) {
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(w.r, b[:]); err != nil {
			return 0, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(w.r, b[:]); err != nil {
			return 0, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > maxWSFrame {
		return 0, errors.New("ws frame too large")
	}
	return int(n), nil
}

func (w *wsConn) writeFrame(op byte, payload []byte) error {
	var mask [4]byte
	if err := w.rnd(mask[:]); err != nil {
		return err
	}
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|op)
	n := len(payload)
	switch {
	case n <= 125:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 65535:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		hdr = append(hdr, 0x80|127)
		hdr = append(hdr, b[:]...)
	}
	hdr = append(hdr, mask[:]...)
	if _, err := w.c.Write(hdr); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	masked := make([]byte, n)
	for i, v := range payload {
		masked[i] = v ^ mask[i%4]
	}
	_, err := w.c.Write(masked)
	return err
}
