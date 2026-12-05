//go:build !router

package rmbt

import (
	"strconv"
	"sync"
	"time"
)

// Record is one point of a transfer: the time since the phase's start in nanoseconds and the
// bytes moved by then (specification phase 4 and 6).
type Record struct {
	T int64
	B int64
}

// Elapsed is the monotonic time since a phase's start (the caller's clock).
type Elapsed func() time.Duration

// Block is the outcome of one pretest block: bytes moved and the server's TIME.
type Block struct {
	Bytes int64
	NS    int64
}

// The specification's pretest growth: k chunks doubling up to 8, then the chunk size doubles.
const (
	pretestMaxChunks = 8
	pretestMaxRounds = 64 // a bound on the loop whatever the clock says
)

// PretestDown is phase 2 on one connection: GETCHUNKS blocks, doubling while less than d has
// passed; it returns the last block and the chunks moved in all. count gets every payload byte.
func (c *Conn) PretestDown(d time.Duration, el Elapsed, count func(int)) (Block, int, error) {
	return c.pretest(d, el, func(k, s int) (Block, error) {
		var got int64
		if err := c.command("GETCHUNKS", "GETCHUNKS "+strconv.Itoa(k)+" "+strconv.Itoa(s)); err != nil {
			return Block{}, err
		}
		n, err := c.recvChunks(s, func(total int64) { count(int(total - got)); got = total })
		if err != nil {
			return Block{}, err
		}
		if n != int64(k)*int64(s) {
			return Block{}, protoErr("pretest block size")
		}
		return c.okTime(n)
	})
}

// PretestUp is phase 5 on one connection: PUTNORESULT blocks of k chunks, doubling like the
// download pretest.
func (c *Conn) PretestUp(d time.Duration, el Elapsed, src *Source, count func(int)) (Block, int, error) {
	return c.pretest(d, el, func(k, s int) (Block, error) {
		if err := c.command("PUTNORESULT", "PUTNORESULT "+strconv.Itoa(s)); err != nil {
			return Block{}, err
		}
		if err := c.expectOK(); err != nil {
			return Block{}, err
		}
		for i := 1; i <= k; i++ {
			end := byte(endMore)
			if i == k {
				end = endLast
			}
			if err := c.sendChunk(src, s, end, count); err != nil {
				return Block{}, err
			}
		}
		t, err := c.readTime()
		return Block{Bytes: int64(k) * int64(s), NS: t}, err
	})
}

// pretest runs blocks with the specification's growth while less than d has passed.
func (c *Conn) pretest(d time.Duration, el Elapsed, block func(k, s int) (Block, error)) (Block, int, error) {
	k, s, chunks := 1, c.ChunkDefault, 0
	var last Block
	for round := 0; round < pretestMaxRounds; round++ {
		b, err := block(k, s)
		if err != nil {
			return last, chunks, err
		}
		last, chunks = b, chunks+k
		if el() >= d {
			break
		}
		if k < pretestMaxChunks {
			k *= 2
		} else if s*2 <= c.ChunkMax {
			s *= 2
		} else {
			k *= 2
		}
	}
	return last, chunks, nil
}

// okTime sends OK after a download block and reads its TIME.
func (c *Conn) okTime(n int64) (Block, error) {
	if err := c.writeLine("OK"); err != nil {
		return Block{}, err
	}
	t, err := c.readTime()
	return Block{Bytes: n, NS: t}, err
}

func (c *Conn) expectOK() error {
	line, err := c.readLine()
	if err != nil {
		return err
	}
	if string(line) != "OK" {
		return protoErr("OK expected")
	}
	return nil
}

// Ping is one latency sample: the client's time from PING sent to PONG read, the server's time
// from PONG sent to OK read, and the time of the sample since the phase's start.
type Ping struct {
	Client, Server, At int64
}

// MaxPings is the specification's p_max.
const MaxPings = 200

// Pings is phase 3: at least minPings and at least tp, at most MaxPings (specification phase 3).
func (c *Conn) Pings(minPings int, tp time.Duration, el Elapsed) ([]Ping, error) {
	out := make([]Ping, 0, MaxPings)
	for len(out) < MaxPings && (len(out) < minPings || el() < tp) {
		if err := c.command("PING", "PING"); err != nil {
			return out, err
		}
		t0 := el()
		line, err := c.readLine()
		if err != nil {
			return out, err
		}
		if string(line) != "PONG" {
			return out, protoErr("PONG expected")
		}
		client := el() - t0
		if err := c.writeLine("OK"); err != nil {
			return out, err
		}
		srv, err := c.readTime()
		if err != nil {
			return out, err
		}
		out = append(out, Ping{Client: int64(client), Server: srv, At: int64(t0)})
	}
	return out, nil
}

// Download is phase 4 on one connection: GETTIME t s; a record at every chunk end (client time
// since start, which is the barrier's release). It returns the records and the server's TIME (0
// when the end chunk or the TIME line did not come).
func (c *Conn) Download(t time.Duration, s int, el Elapsed, count func(int)) ([]Record, int64, error) {
	secs := int((t + time.Second - 1) / time.Second)
	recs := make([]Record, 0, 256)
	if err := c.command("GETTIME", "GETTIME "+strconv.Itoa(secs)+" "+strconv.Itoa(s)); err != nil {
		return recs, 0, err
	}
	var got int64
	_, err := c.recvChunks(s, func(total int64) {
		count(int(total - got))
		got = total
		recs = keep(recs, Record{T: int64(el()), B: total})
	})
	if err != nil {
		return recs, 0, err
	}
	b, err := c.okTime(got)
	return recs, b.NS, err
}

// Upload is phase 6 on one connection: PUT s, chunks until t has passed, then the end chunk;
// the server's "TIME <t> BYTES <b>" lines are the records (specification phase 6), read while
// sending. It returns the records and the server's final TIME (0 when it did not come).
func (c *Conn) Upload(t time.Duration, s int, el Elapsed, src *Source, count func(int)) ([]Record, int64, error) {
	if err := c.command("PUT", "PUT "+strconv.Itoa(s)); err != nil {
		return nil, 0, err
	}
	if err := c.expectOK(); err != nil {
		return nil, 0, err
	}
	var (
		wg      sync.WaitGroup
		recs    []Record
		final   int64
		readErr error
		start   = el()
		sendErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		recs, final, readErr = c.uploadRecords()
	}()
	for {
		end := byte(endMore)
		if el()-start >= t {
			end = endLast
		}
		if sendErr = c.sendChunk(src, s, end, count); sendErr != nil || end == endLast {
			break
		}
	}
	if sendErr != nil {
		_ = c.c.Close() // ends the reader
	}
	wg.Wait()
	if sendErr != nil {
		return recs, 0, sendErr
	}
	return recs, final, readErr
}

// uploadRecords reads TIME/BYTES lines until the final TIME line.
func (c *Conn) uploadRecords() ([]Record, int64, error) {
	recs := make([]Record, 0, 256)
	for {
		line, err := c.readLine()
		if err != nil {
			return recs, 0, err
		}
		t, b, err := ParseTimeLine(line)
		if err != nil {
			return recs, 0, err
		}
		if b < 0 {
			return recs, t, nil
		}
		if n := len(recs); n > 0 && (t < recs[n-1].T || b < recs[n-1].B) {
			return recs, 0, protoErr("records not monotone")
		}
		recs = keep(recs, Record{T: t, B: b})
	}
}

// keep appends r, or replaces the last record once maxRecords are held (bounded memory).
func keep(recs []Record, r Record) []Record {
	if len(recs) < maxRecords {
		return append(recs, r)
	}
	recs[len(recs)-1] = r
	return recs
}

// maxRecords bounds one connection's records (a server reports at most every 1 ms; 30 s + 3 s).
const maxRecords = 40000
