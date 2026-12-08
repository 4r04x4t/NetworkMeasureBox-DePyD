//go:build router

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"nmb/internal/speed/memguard"
)

// settle frees memory once and returns as soon as MemAvailable is at the guard's start level.
func TestSettleReturnsWhenMemoryIsBack(t *testing.T) {
	frees, reads := 0, 0
	avail := func() (int64, error) {
		reads++
		if reads < 3 {
			return memguard.RouterLimits().Start - 1, nil
		}
		return memguard.RouterLimits().Start, nil
	}
	settle(context.Background(), func() { frees++ }, avail, time.Millisecond, time.Minute)
	if frees != 1 || reads != 3 {
		t.Fatalf("frees %d reads %d", frees, reads)
	}
}

// settle never waits past its cap, also when MemAvailable cannot be read (the guard refuses then).
func TestSettleIsBounded(t *testing.T) {
	start := time.Now()
	settle(context.Background(), func() {}, func() (int64, error) { return 0, errors.New("no proc") },
		time.Millisecond, 30*time.Millisecond)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("waited %v", d)
	}
}
