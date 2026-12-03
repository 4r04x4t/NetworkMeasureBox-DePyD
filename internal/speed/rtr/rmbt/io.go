//go:build !router

package rmbt

import (
	"bytes"
	"io"
	"sync/atomic"
)

// fill reads more bytes into the buffer; it is called only when the buffer is empty.
func (c *Conn) fill() error {
	c.r, c.w = 0, 0
	n, err := c.c.Read(c.buf)
	c.w = n
	if n > 0 {
		return nil
	}
	if err == nil {
		err = io.ErrNoProgress
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// readLine reads one line ended by LF (a CR before it is dropped) of at most MaxLine bytes. The
// returned slice is valid until the next read.
func (c *Conn) readLine() ([]byte, error) {
	var line []byte
	for {
		if c.r == c.w {
			if err := c.fill(); err != nil {
				return nil, err
			}
		}
		avail := c.buf[c.r:c.w]
		i := bytes.IndexByte(avail, '\n')
		if i < 0 {
			if len(line)+len(avail) > MaxLine+1 {
				return nil, protoErr("line too long")
			}
			line = append(line, avail...)
			c.r = c.w
			continue
		}
		if len(line)+i > MaxLine+1 {
			return nil, protoErr("line too long")
		}
		line = append(line, avail[:i]...)
		c.r += i + 1
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) > MaxLine {
			return nil, protoErr("line too long")
		}
		return line, nil
	}
}

// writeLine writes s and LF in one write.
func (c *Conn) writeLine(s string) error {
	if len(s) > MaxLine || !printable(s) {
		return protoErr("line not sendable")
	}
	_, err := c.c.Write([]byte(s + "\n"))
	return err
}

// recvChunks reads chunks of size s until the chunk that ends with 0xFF: only each chunk's last
// byte is looked at, and no byte is copied. onChunk gets the bytes read so far at every chunk
// end. A chunk ending with another byte than 0x00 or 0xFF is a protocol error.
func (c *Conn) recvChunks(s int, onChunk func(total int64)) (int64, error) {
	var total int64
	pos := 0
	for {
		if c.r == c.w {
			if err := c.fill(); err != nil {
				return total, err
			}
		}
		avail := c.w - c.r
		need := s - pos
		if avail < need {
			pos += avail
			total += int64(avail)
			c.r = c.w
			continue
		}
		last := c.buf[c.r+need-1]
		c.r += need
		total += int64(need)
		pos = 0
		if onChunk != nil {
			onChunk(total)
		}
		switch last {
		case endMore:
		case endLast:
			return total, nil
		default:
			return total, protoErr("chunk end byte")
		}
	}
}

// Source is the upload data: high-entropy bytes (crypto/rand), cycled, so the stream does not
// compress (specification "General requirements", F-M08-05). It is read only, shared by every
// connection of a run.
type Source struct {
	b []byte
	n atomic.Uint32
}

// start is a new connection's offset into the block: connections never send the same bytes at
// the same time.
func (s *Source) start() int { return int(s.n.Add(1)%8) * 131071 % len(s.b) }

// SourceSize is the length of the random block a run uses.
const SourceSize = 1 << 20

// NewSource fills a block of SourceSize from random.
func NewSource(random func([]byte) error) (*Source, error) {
	b := make([]byte, SourceSize)
	if err := random(b); err != nil {
		return nil, err
	}
	return &Source{b: b}, nil
}

// sendChunk writes one chunk of size s from src at the connection's offset (cycled), its last
// byte set to end, through the connection's own scratch buffer: no allocation per chunk.
// onWrite gets each written count.
func (c *Conn) sendChunk(src *Source, s int, end byte, onWrite func(int)) error {
	if !c.offSet {
		c.off, c.offSet = src.start(), true
	}
	off := &c.off
	left := s
	for left > 0 {
		n := min(left, len(c.scratch))
		p := c.scratch[:n]
		for filled := 0; filled < n; {
			k := copy(p[filled:], src.b[*off:])
			filled += k
			*off = (*off + k) % len(src.b)
		}
		left -= n
		if left == 0 {
			p[n-1] = end
		}
		w, err := c.c.Write(p)
		if onWrite != nil && w > 0 {
			onWrite(w)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
