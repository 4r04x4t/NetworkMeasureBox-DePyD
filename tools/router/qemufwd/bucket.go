package main

import "time"

// clock is what the bucket reads and waits on (the tests give a fake one).
type clock interface {
	Now() time.Time
	Sleep(time.Duration)
}

type realClock struct{}

func (realClock) Now() time.Time        { return time.Now() }
func (realClock) Sleep(d time.Duration) { time.Sleep(d) }

// bucket is a byte budget refilled at bps/8 bytes a second, holding at most one second of it
// (a burst after a pause is one second's worth, not more).
type bucket struct {
	c      clock
	rate   float64 // bytes per second
	tokens float64
	last   time.Time
}

func newBucket(c clock, bps int64) *bucket {
	r := float64(bps) / 8
	return &bucket{c: c, rate: r, tokens: min(r, chunk), last: c.Now()}
}

func (b *bucket) refill() {
	now := b.c.Now()
	b.tokens = min(b.rate, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
}

// wait returns once n bytes (at most one second's worth) may be taken.
func (b *bucket) wait(n int) {
	need := min(float64(n), b.rate)
	for b.refill(); b.tokens < need; b.refill() {
		b.c.Sleep(time.Duration((need - b.tokens) / b.rate * float64(time.Second)))
	}
}

// took spends n bytes (the budget may go below zero after a full chunk; the next wait pays it).
func (b *bucket) took(n int) {
	b.tokens -= float64(n)
}
