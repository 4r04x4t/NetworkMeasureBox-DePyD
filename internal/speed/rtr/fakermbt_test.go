//go:build !router

package rtr

import (
	"bufio"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"nmb/internal/testbed/clock"
)

// fakeRMBT is an RMBT test server following the specification 1.1.1 and rmbtd.c: the upgrade
// mode (-w: the request first, 101 with the trailing NUL) or the no-upgrade mode (the greeting
// at once; a GET is a violation), the token check, CHUNKSIZE, GETCHUNKS, GETTIME, PUT with
// TIME/BYTES, PUTNORESULT, PING, QUIT. Time is the fake clock, which the server moves on as it
// moves data (perChunk for each 4 KiB), so the client's clock sees a deterministic line.
type fakeRMBT struct {
	clk       *clock.FakeClock
	upgrade   bool
	token     string
	pingNS    []int64
	perKiB    time.Duration
	failPut   bool // close the connection on PUTNORESULT and PUT: every upload connection lost
	longLine  bool
	badChunk  bool // CHUNKSIZE out of range
	mu        sync.Mutex
	cmds      []string
	violation string
	upBytes   int64
	upSample  []byte
	sampler   net.Conn // the one connection whose upload is sampled (compression is per flow)
	pings     int
}

func (f *fakeRMBT) note(cmd string) {
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	f.mu.Unlock()
}

func (f *fakeRMBT) violate(v string) {
	f.mu.Lock()
	if f.violation == "" {
		f.violation = v
	}
	f.mu.Unlock()
}

func (f *fakeRMBT) serve(c net.Conn) {
	br := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	if !f.greet(br, w) {
		return
	}
	for {
		_, _ = w.WriteString("ACCEPT GETCHUNKS GETTIME PUT PUTNORESULT PING QUIT\n")
		_ = w.Flush()
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		f.note(strings.TrimSpace(line))
		if !f.command(strings.Fields(line), br, w, c) {
			return
		}
	}
}

func (f *fakeRMBT) greet(br *bufio.Reader, w *bufio.Writer) bool {
	if f.upgrade {
		for {
			l, err := br.ReadString('\n')
			if err != nil {
				return false
			}
			if l == "\r\n" {
				break
			}
		}
		_, _ = w.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: RMBT\r\n\r\n\x00")
	}
	if f.longLine {
		_, _ = w.WriteString(strings.Repeat("x", 2000) + "\n")
		_ = w.Flush()
		return false
	}
	_, _ = w.WriteString("RMBTv1.2.0\nACCEPT TOKEN QUIT\n")
	_ = w.Flush()
	line, err := br.ReadString('\n')
	if err != nil {
		return false
	}
	if strings.HasPrefix(line, "GET ") {
		f.violate("GET in no-upgrade mode")
		return false
	}
	if strings.TrimSpace(line) != "TOKEN "+f.token {
		_, _ = w.WriteString("ERR\n")
		_ = w.Flush()
		return false
	}
	cs := "CHUNKSIZE 4096 4096 4194304\n"
	if f.badChunk {
		cs = "CHUNKSIZE 99999999999\n"
	}
	_, _ = w.WriteString("OK\n" + cs)
	return true
}

func (f *fakeRMBT) command(fields []string, br *bufio.Reader, w *bufio.Writer, c net.Conn) bool {
	if len(fields) == 0 {
		return false
	}
	arg := func(i int) int {
		if len(fields) <= i {
			return 4096
		}
		v, _ := strconv.Atoi(fields[i])
		return v
	}
	switch fields[0] {
	case "GETCHUNKS":
		return f.sendChunks(br, w, arg(1), arg(2), 0)
	case "GETTIME":
		return f.sendChunks(br, w, 0, arg(2), time.Duration(arg(1))*time.Second)
	case "PUTNORESULT", "PUT":
		if f.failPut {
			_ = c.Close()
			return false
		}
		return f.receive(c, br, w, arg(1), fields[0] == "PUT")
	case "PING":
		return f.ping(br, w)
	case "QUIT":
		_, _ = w.WriteString("BYE\n")
		_ = w.Flush()
	}
	return false
}

func (f *fakeRMBT) advance(n int) { f.clk.Advance(f.perKiB * time.Duration(n) / 1024) }

// sendChunks sends k chunks (k > 0) or chunks for d (GETTIME), the last ending 0xFF, then
// reads OK and answers TIME.
func (f *fakeRMBT) sendChunks(br *bufio.Reader, w *bufio.Writer, k, s int, d time.Duration) bool {
	start := f.clk.Mono()
	buf := make([]byte, s)
	for i := 1; ; i++ {
		last := (k > 0 && i == k) || (k == 0 && f.clk.Mono().Sub(start) >= d)
		buf[s-1] = 0
		if last {
			buf[s-1] = 0xFF
		}
		if _, err := w.Write(buf); err != nil {
			return false
		}
		_ = w.Flush()
		f.advance(s)
		if last {
			break
		}
	}
	if l, err := br.ReadString('\n'); err != nil || strings.TrimSpace(l) != "OK" {
		f.violate("no OK after chunks")
		return false
	}
	_, _ = w.WriteString("TIME " + strconv.FormatInt(int64(f.clk.Mono().Sub(start))+1, 10) + "\n")
	return true
}

// receive reads chunks until 0xFF; PUT reports TIME/BYTES after every chunk.
func (f *fakeRMBT) receive(c net.Conn, br *bufio.Reader, w *bufio.Writer, s int, put bool) bool {
	_, _ = w.WriteString("OK\n")
	_ = w.Flush()
	start := f.clk.Mono()
	buf := make([]byte, s)
	var total int64
	for {
		if _, err := io.ReadFull(br, buf); err != nil {
			return false
		}
		total += int64(s)
		f.keepUpload(c, buf)
		f.advance(s)
		ns := int64(f.clk.Mono().Sub(start)) + 1
		if buf[s-1] == 0xFF {
			_, _ = w.WriteString("TIME " + strconv.FormatInt(ns, 10) + "\n")
			return true
		}
		if buf[s-1] != 0 {
			f.violate("chunk end byte")
			return false
		}
		if put {
			_, _ = w.WriteString("TIME " + strconv.FormatInt(ns, 10) + " BYTES " + strconv.FormatInt(total, 10) + "\n")
			_ = w.Flush()
		}
	}
}

func (f *fakeRMBT) keepUpload(c net.Conn, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upBytes += int64(len(b))
	if f.sampler == nil {
		f.sampler = c
	}
	if f.sampler == c && len(f.upSample) < 256<<10 {
		f.upSample = append(f.upSample, b[:min(len(b), 256<<10-len(f.upSample))]...)
	}
}

func (f *fakeRMBT) ping(br *bufio.Reader, w *bufio.Writer) bool {
	_, _ = w.WriteString("PONG\n")
	_ = w.Flush()
	if l, err := br.ReadString('\n'); err != nil || strings.TrimSpace(l) != "OK" {
		return false
	}
	f.mu.Lock()
	ns := f.pingNS[f.pings%len(f.pingNS)]
	f.pings++
	f.mu.Unlock()
	f.clk.Advance(50 * time.Millisecond)
	_, _ = w.WriteString("TIME " + strconv.FormatInt(ns, 10) + "\n")
	return true
}
