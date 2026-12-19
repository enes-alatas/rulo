package loop

import (
	"sync"
	"time"
)

// DefaultReleaseInterval is how far apart the hub lets go the loops a lift
// released with messages waiting (ADR-0047, #1982): long enough for one
// loop's first turn to report its plan usage, so a cap that turn crossed
// holds the next loop before it starts.
const DefaultReleaseInterval = 30 * time.Second

// Release spaces out the first turns of the loops a lift lets go. Loops on
// one Claude login share its reset, so without it every loop the limit
// held took a turn at the same moment, each after a hold long enough for
// its prompt cache to have expired (#1982). Each loop asks for its slot as
// it reaches the lift, and slots are interval apart in that order. One
// Release serves the whole hub; a nil one lets every loop go at once.
type Release struct {
	interval time.Duration
	mu       sync.Mutex
	next     int64 // the earliest the next slot may be, unix ms
}

// NewRelease returns a Release whose slots are interval apart.
func NewRelease(interval time.Duration) *Release {
	return &Release{interval: interval}
}

// Slot returns when a loop let go at the time at takes its first turn: at
// itself, or interval after the last slot handed out, whichever is later.
func (release *Release) Slot(at int64) int64 {
	if release == nil {
		return at
	}
	release.mu.Lock()
	defer release.mu.Unlock()
	slot := max(at, release.next)
	release.next = slot + release.interval.Milliseconds()
	return slot
}
