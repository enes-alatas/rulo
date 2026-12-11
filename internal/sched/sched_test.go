package sched

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// tickCounter records which loops were ticked.
type tickCounter struct{ ticked chan string }

func (counter tickCounter) Tick(loopID string) bool {
	counter.ticked <- loopID
	return true
}

func (tickCounter) CheckHealth() {}

// Only the ticks that came due while the hub was down are pushed out: a
// tick asked for once the scheduler runs, as a new loop's first is, fires
// at once (#595). Run used to rescan on start, beside the API, and jittered
// such a tick up to a minute out.
func TestATickAskedForOnceTheSchedulerRunsFiresAtOnce(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, id := range []string{"overdue", "fresh"} {
		loopRecord := store.Loop{
			ID: id, Name: id, Mission: "m", Status: store.StatusActive,
			WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed,
			Runtime: store.RuntimeBare, TickIntervalSec: 3600, CreatedAt: 1, UpdatedAt: 1,
		}
		if err := db.Loops().Create(ctx, &loopRecord); err != nil {
			t.Fatal(err)
		}
	}
	downSince := time.Now().Add(-time.Hour).UnixMilli()
	if err := db.Schedule().Set(ctx, "overdue", downSince); err != nil {
		t.Fatal(err)
	}

	counter := tickCounter{ticked: make(chan string, 8)}
	scheduler := New(db, bus.New(), counter, nil)
	scheduler.Recover(ctx)
	entry, err := db.Schedule().Get(ctx, "overdue")
	if err != nil || entry.NextTickAt <= downSince {
		t.Fatalf("the tick due while the hub was down = %+v, %v; want it moved past now", entry, err)
	}
	// stand the overdue tick out of the way, so only the fresh one can fire
	if err := db.Schedule().Set(ctx, "overdue", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// asked for before Run has looked at the schedule: the race itself
	scheduler.ScheduleNow("fresh")
	go scheduler.Run(ctx)
	select {
	case loopID := <-counter.ticked:
		if loopID != "fresh" {
			t.Errorf("ticked %s, want fresh", loopID)
		}
	case <-time.After(5 * time.Second):
		t.Error("a tick asked for once the scheduler runs did not fire within 5s")
	}
}

// A turn's clock-time ask, resolved by the actor, is set as it is, past
// the loop's longest wake; a duration is still clamped to the range, and
// no trailer is the interval (#1897).
func TestScheduleAfterTurnTakesAClockTimeAsItIs(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	loopRecord := store.Loop{
		ID: "pacer", Name: "pacer", Mission: "m", Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingSelf, Runtime: store.RuntimeBare,
		TickIntervalSec: 1800, MinWakeSec: 300, MaxWakeSec: 14400, CreatedAt: 1, UpdatedAt: 1,
	}
	if err := db.Loops().Create(ctx, &loopRecord); err != nil {
		t.Fatal(err)
	}
	scheduler := New(db, bus.New(), tickCounter{ticked: make(chan string, 1)}, nil)
	nextIn := func() time.Duration {
		t.Helper()
		entry, err := db.Schedule().Get(ctx, "pacer")
		if err != nil {
			t.Fatal(err)
		}
		return time.Until(time.UnixMilli(entry.NextTickAt))
	}
	near := func(got, want time.Duration) bool { return got > want-time.Minute && got <= want }

	tenHours := time.Now().Add(10 * time.Hour)
	scheduler.ScheduleAfterTurn(&loopRecord, 0, true, tenHours)
	if got := nextIn(); !near(got, 10*time.Hour) {
		t.Errorf("a clock-time ask 10h out set the next wake %s out", got)
	}
	scheduler.ScheduleAfterTurn(&loopRecord, 10*time.Hour, true, time.Time{})
	if got := nextIn(); !near(got, 4*time.Hour) {
		t.Errorf("a 10h duration set the next wake %s out, want the longest wake, 4h", got)
	}
	scheduler.ScheduleAfterTurn(&loopRecord, 0, false, time.Time{})
	if got := nextIn(); !near(got, 30*time.Minute) {
		t.Errorf("no trailer set the next wake %s out, want the interval, 30m", got)
	}
}
