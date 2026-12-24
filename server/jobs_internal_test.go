package server

import (
	"testing"
	"time"
)

func TestUntilNextRun(t *testing.T) {
	const every = time.Minute
	for took, want := range map[time.Duration]time.Duration{
		0:                            every,
		10 * time.Second:             50 * time.Second,
		every + 5*time.Millisecond:   0, // stopped by its timeout
		every + 30*time.Second:       30 * time.Second,
		2*every + 5*time.Millisecond: 0,
		2*every + 20*time.Second:     40 * time.Second,
	} {
		if got := untilNextRun(took, every); got != want {
			t.Errorf("took %s: got %s, want %s", took, got, want)
		}
	}
}
