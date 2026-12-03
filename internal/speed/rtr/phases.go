//go:build !router

package rtr

import (
	"context"
	"errors"

	"nmb/internal/speed"
	"nmb/internal/speed/rtr/rmbt"
)

// pretestDown is phase 2 on every open connection: the summed rate of the last blocks decides
// the download threads and chunk size (brief 3.4 #7, #8).
func (t *test) pretestDown(ctx context.Context) speed.Reason {
	conns := t.live()
	blocks, chunks := make([]rmbt.Block, len(conns)), make([]int, len(conns))
	errs := t.phase(ctx, conns, 2*pretestD+stallBound, func(i int, c *rmbt.Conn, el rmbt.Elapsed) error {
		var err error
		blocks[i], chunks[i], err = c.PretestDown(pretestD, el, noCount)
		return err
	})
	rate, least, ok := sumBlocks(blocks, chunks, errs)
	if !ok {
		return phaseReason("pretest_down")
	}
	c0 := conns[0].c
	t.out.pretestDown = rate
	t.out.down.threads = rmbt.DownThreads(rate, least, len(t.live()))
	t.out.chunkDown = rmbt.ChunkSize(rate, c0.ChunkMin, c0.ChunkMax)
	return ""
}

// pretestUp is phase 5 on every open connection (brief 3.4 #12; F-M08-04: Python had none).
func (t *test) pretestUp(ctx context.Context) speed.Reason {
	conns := t.live()
	if len(conns) == 0 {
		return phaseReason("pretest_up")
	}
	blocks, chunks := make([]rmbt.Block, len(conns)), make([]int, len(conns))
	errs := t.phase(ctx, conns, 2*pretestD+stallBound, func(i int, c *rmbt.Conn, el rmbt.Elapsed) error {
		var err error
		blocks[i], chunks[i], err = c.PretestUp(pretestD, el, t.src, noCount)
		return err
	})
	rate, least, ok := sumBlocks(blocks, chunks, errs)
	if !ok {
		return phaseReason("pretest_up")
	}
	c0 := conns[0].c
	t.out.pretestUp = rate
	t.out.up.threads = rmbt.UpThreads(rate, least, len(t.live()))
	t.out.chunkUp = rmbt.ChunkSize(rate, c0.ChunkMin, c0.ChunkMax)
	return ""
}

// sumBlocks sums the rates of the connections whose pretest finished, and the fewest chunks one
// of them moved.
func sumBlocks(blocks []rmbt.Block, chunks []int, errs []error) (float64, int, bool) {
	var rate float64
	least, any := -1, false
	for i, b := range blocks {
		if errs[i] != nil || b.NS <= 0 || b.Bytes <= 0 {
			continue
		}
		rate += rmbt.BitsPerSecond(uint64(b.Bytes), b.NS) // #nosec G115 -- > 0
		if least < 0 || chunks[i] < least {
			least = chunks[i]
		}
		any = true
	}
	return rate, least, any
}

// ping is phase 3 on the first open connection (brief 3.4 #9): no sample is a failed run.
func (t *test) ping(ctx context.Context) speed.Reason {
	conns := t.live()
	if len(conns) == 0 {
		return phaseReason("ping")
	}
	var pings []rmbt.Ping
	errs := t.phase(ctx, conns[:1], pingTP+stallBound, func(_ int, c *rmbt.Conn, el rmbt.Elapsed) error {
		var err error
		pings, err = c.Pings(min(t.p.pings, rmbt.MaxPings), pingTP, el)
		return err
	})
	switch {
	case errors.Is(errs[0], rmbt.ErrProtocol):
		return ReasonProtocol
	case errs[0] != nil || len(pings) == 0:
		return phaseReason("ping")
	}
	t.out.pings = pings
	return ""
}

// download is phase 4 on n_d connections from one barrier; a connection still busy at t + w_2
// is closed and its records up to then count (F-M08-12).
func (t *test) download(ctx context.Context) speed.Reason {
	conns := t.live()
	n := min(t.out.down.threads, len(conns))
	conns = conns[:n]
	recs := make([][]rmbt.Record, n)
	t.phase(ctx, conns, t.p.duration+graceW2, func(i int, c *rmbt.Conn, el rmbt.Elapsed) error {
		var err error
		recs[i], _, err = c.Download(t.p.duration, t.out.chunkDown, el, noCount)
		return err
	})
	t.out.down = direction(n, recs)
	if !t.out.down.measured {
		return phaseReason("download")
	}
	return ""
}

// upload is phase 6 on n_u connections from one barrier, with the server's records.
func (t *test) upload(ctx context.Context) speed.Reason {
	conns := t.live()
	n := min(t.out.up.threads, len(conns))
	conns = conns[:n]
	recs := make([][]rmbt.Record, n)
	t.phase(ctx, conns, t.p.duration+2*graceW2, func(i int, c *rmbt.Conn, el rmbt.Elapsed) error {
		var err error
		recs[i], _, err = c.Upload(t.p.duration, t.out.chunkUp, el, t.src, noCount)
		return err
	})
	t.out.up = direction(n, recs)
	if !t.out.up.measured {
		return phaseReason("upload")
	}
	return ""
}

func direction(n int, recs [][]rmbt.Record) dirOut {
	d := dirOut{threads: n, records: recs}
	d.bytes, d.tstar, d.measured = rmbt.Rate(recs)
	d.measured = d.measured && d.bytes > 0
	return d
}
