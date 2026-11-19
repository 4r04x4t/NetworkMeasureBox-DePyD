package nl

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"golang.org/x/sys/unix"
)

// Netem attribute types (linux/pkt_sched.h, the enum after "Network emulator"; x/sys has no names
// for them): TCA_NETEM_UNSPEC 0, CORR 1, DELAY_DIST 2, REORDER 3, CORRUPT 4, LOSS 5, RATE 6, ECN
// 7, RATE64 8, PAD 9, LATENCY64 10, JITTER64 11.
const (
	netemReorder   = 3
	netemRate      = 6
	netemLatency64 = 10
	netemJitter64  = 11
)

// tcHRoot is TC_H_ROOT: the qdisc is the link's root.
const tcHRoot = 0xffffffff

// netemQoptLen is the size of struct tc_netem_qopt (six __u32).
const netemQoptLen = 24

// defaultLimit is netem's own default queue length in packets.
const defaultLimit = 1000

// Netem is an impairment of a link's outgoing traffic (tc-netem(8)): delay with jitter, loss,
// duplication and reordering as percentages, and a rate in bytes per second (0: none).
type Netem struct {
	Delay        time.Duration
	Jitter       time.Duration
	LossPct      float64
	DuplicatePct float64
	ReorderPct   float64
	RateBytes    uint32
	Limit        uint32 // queue length in packets; 0 gives netem's default of 1000
}

// probability turns a percentage into the kernel's scaled u32 (0 none, ~0 all).
func probability(pct float64) (uint32, error) {
	if pct < 0 || pct > 100 || math.IsNaN(pct) {
		return 0, fmt.Errorf("nl: percentage %v outside 0-100", pct)
	}
	return uint32(math.Round(pct / 100 * math.MaxUint32)), nil
}

// NetemBody is the body of RTM_NEWQDISC for a netem root qdisc on a link. The delay and the
// jitter go in TCA_NETEM_LATENCY64 and TCA_NETEM_JITTER64 (nanoseconds), which the kernel takes
// over the qopt fields, so no tick conversion is needed.
func NetemBody(order binary.ByteOrder, index int32, n Netem) ([]byte, error) {
	if n.Delay < 0 || n.Jitter < 0 {
		return nil, fmt.Errorf("nl: negative delay or jitter")
	}
	loss, err := probability(n.LossPct)
	if err != nil {
		return nil, err
	}
	dup, err := probability(n.DuplicatePct)
	if err != nil {
		return nil, err
	}
	reorder, err := probability(n.ReorderPct)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 20) // struct tcmsg
	head[0] = unix.AF_UNSPEC
	order.PutUint32(head[4:], uint32(index)) // #nosec G115 -- the kernel's tcm_ifindex
	order.PutUint32(head[8:], 0x10000)       // handle 1:0
	order.PutUint32(head[12:], tcHRoot)
	b := NewBuilder(order).Raw(head).String(unix.TCA_KIND, "netem")
	b.Nest(unix.TCA_OPTIONS, false, func(b *Builder) {
		b.Raw(netemQopt(order, n, loss, dup, reorder))
		b.U64(netemLatency64, uint64(n.Delay)) // #nosec G115 -- checked not negative
		b.U64(netemJitter64, uint64(n.Jitter)) // #nosec G115 -- checked not negative
		if reorder != 0 {
			b.Bytes(netemReorder, pair(order, reorder, 0))
		}
		if n.RateBytes != 0 {
			b.Bytes(netemRate, append(pair(order, n.RateBytes, 0), make([]byte, 8)...))
		}
	})
	return b.Done()
}

func netemQopt(order binary.ByteOrder, n Netem, loss, dup, reorder uint32) []byte {
	limit := n.Limit
	if limit == 0 {
		limit = defaultLimit
	}
	q := make([]byte, netemQoptLen)
	order.PutUint32(q[4:], limit)
	order.PutUint32(q[8:], loss)
	if reorder != 0 {
		order.PutUint32(q[12:], 1) // gap: a reorder probability needs a gap
	}
	order.PutUint32(q[16:], dup)
	return q
}

func pair(order binary.ByteOrder, a, b uint32) []byte {
	p := make([]byte, 8)
	order.PutUint32(p, a)
	order.PutUint32(p[4:], b)
	return p
}

// AddNetem puts a netem qdisc on a link.
func (c *Conn) AddNetem(index int32, n Netem) error {
	body, err := NetemBody(c.order, index, n)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWQDISC, FlagCreate|FlagReplace, body)
	return wrap("adding netem", err)
}
