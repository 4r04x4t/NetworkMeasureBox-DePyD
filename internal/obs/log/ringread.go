package log

import (
	"context"
	"encoding/json"
	"strings"
)

// Reading limits (F-04c 3.6.4; brief 3.4, O-F04-320, O-F04-353).
const (
	TailLimitMax     = 2000
	TailLimitDefault = 200
	QMax             = 200
	// PagePayload is what the records of one answer may take: the frame (64 KiB) minus the
	// envelope reserve (1 KiB, brief 3.11.3) minus room for the cursor, lost and more.
	PagePayload = 63<<10 - 160
)

// Cursor is the place of a line in a process's ring: {boot, pid, seq} (F-04c 3.6.4).
type Cursor struct {
	Boot string `json:"boot"`
	PID  int    `json:"pid"`
	Seq  int64  `json:"seq"`
}

// Filter is a log.tail or log.follow request.
type Filter struct {
	MinLevel Level // used when LevelSet; the zero Filter takes every level
	LevelSet bool
	Comp     string // prefix of comp
	Sub      string // prefix of sub
	Q        string // case-insensitive substring of event, msg, err and the values text
	Limit    int    // 1..2000; 0 is 200
	After    *Cursor
}

// Page is a log.tail answer, and each event of log.follow: the lines in seq order (newest
// last), the cursor of the last line, the lines lost between the cursor and the oldest kept, and
// more when matching lines were left out (newer ones with a cursor, older ones without).
type Page struct {
	Records []json.RawMessage `json:"records"`
	Cursor  Cursor            `json:"cursor"`
	Lost    int64             `json:"lost"`
	More    bool              `json:"more"`
}

// match reports whether an entry passes the filter; q is lower case ASCII.
func (f *Filter) match(e *ringEntry, q []byte) bool {
	if f.LevelSet && e.level < f.MinLevel || !strings.HasPrefix(e.comp, f.Comp) || !strings.HasPrefix(e.sub, f.Sub) {
		return false
	}
	if len(q) == 0 {
		return true
	}
	for _, s := range e.spans {
		if s[1] > s[0] && containsFold(e.line[s[0]:s[1]], q) {
			return true
		}
	}
	return false
}

// containsFold is a substring search that folds ASCII letters (no regular expression; F-04c
// 3.6.4). Other bytes compare exactly.
func containsFold(hay, q []byte) bool {
	for i := 0; i+len(q) <= len(hay); i++ {
		j := 0
		for j < len(q) && lowerASCII(hay[i+j]) == q[j] {
			j++
		}
		if j == len(q) {
			return true
		}
	}
	return false
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// cursorBoot is this process's boot for cursors.
func (c *Core) cursorBoot() string {
	if bs, ok := c.clk.Boot(); ok && bootOK(bs.Boot) {
		return bs.Boot
	}
	return unknownBoot
}

// Tail answers log.tail from the ring (brief 3.4 paging): with a cursor of this process the
// oldest matching lines after it first, with more when newer ones are left; without a cursor (or
// with one of another instance) the newest matching lines that fit, oldest first, with more when
// older ones are left. Lost counts the lines after the cursor that fell out of the ring.
func (c *Core) Tail(f Filter) Page {
	limit := f.Limit
	if limit <= 0 || limit > TailLimitMax {
		limit = TailLimitDefault
	}
	q := []byte(strings.ToLower(f.Q))
	boot := c.cursorBoot()
	c.mu.Lock()
	defer c.mu.Unlock()
	p := Page{Records: []json.RawMessage{}, Cursor: Cursor{Boot: boot, PID: c.pid, Seq: c.ring.newest}}
	own := f.After != nil && f.After.Boot == boot && f.After.PID == c.pid && f.After.Seq <= c.ring.newest
	if !own {
		if f.After != nil {
			p.Lost = c.ring.lostAfter(0)
		}
		c.newestPage(&p, &f, q, limit)
		return p
	}
	p.Lost = c.ring.lostAfter(f.After.Seq)
	c.forwardPage(&p, &f, q, limit, f.After.Seq)
	return p
}

func (c *Core) forwardPage(p *Page, f *Filter, q []byte, limit int, after int64) {
	used := 0
	c.ring.forward(after, func(e *ringEntry) bool {
		if !f.match(e, q) {
			p.Cursor.Seq = e.seq // scanned: a filtered line is not lost and not read again
			return true
		}
		if len(p.Records) >= limit || used+len(e.line) > PagePayload {
			p.More = true
			return false
		}
		used += len(e.line)
		p.Records = append(p.Records, json.RawMessage(e.line[:len(e.line)-1]))
		p.Cursor.Seq = e.seq
		return true
	})
}

func (c *Core) newestPage(p *Page, f *Filter, q []byte, limit int) {
	used := 0
	var got []json.RawMessage
	c.ring.backward(func(e *ringEntry) bool {
		if !f.match(e, q) {
			return true
		}
		if len(got) >= limit || used+len(e.line) > PagePayload {
			p.More = true
			return false
		}
		used += len(e.line)
		got = append(got, json.RawMessage(e.line[:len(e.line)-1]))
		return true
	})
	for i := len(got) - 1; i >= 0; i-- {
		p.Records = append(p.Records, got[i])
	}
}

// Follow serves log.follow: the first page from the cursor (or the newest lines), then a page of
// each new batch of matching lines, until ctx ends or send fails (a client that does not read
// for 5 s is dropped by the IPC server).
func (c *Core) Follow(ctx context.Context, f Filter, send func(Page) error) error {
	p := c.Tail(f)
	first := true
	for {
		if first || len(p.Records) > 0 || p.Lost > 0 {
			if err := send(p); err != nil {
				return err
			}
			first = false
		}
		cur := p.Cursor
		f.After = &cur
		if !p.More {
			if err := c.waitNewer(ctx, cur.Seq); err != nil {
				return err
			}
		}
		p = c.Tail(f)
	}
}

// waitNewer waits until the ring holds a line after seq, or ctx ends.
func (c *Core) waitNewer(ctx context.Context, seq int64) error {
	c.mu.Lock()
	ch := c.ring.waitCh()
	if c.ring.newest > seq {
		ch = nil
	}
	c.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
