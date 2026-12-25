package sched

import (
	"context"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// tickCounter records which loops were ticked.
type tickCounter struct{ ticked chan string }

func (counter tickCounter) Tick(loopID string) bool {
	counter.ticked <- loopID
	return true
}

func (counter tickCounter) FixedTick(loopID string) bool {
	counter.ticked <- loopID + " fixed"
	return true
}

func (tickCounter) CheckHealth() {}

// Only the ticks that came due while the hub was down are pushed out: a
// tick asked for once the scheduler runs, as a new loop's first is, fires
// at once (#595). Run used to rescan on start, beside the API, and jittered
// such a tick up to a minute out.
func TestATickAskedForOnceTheSchedulerRunsFiresAtOnce(t *testing.T) {
	db, err := sqlitetest.Open(t.TempDir())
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
	db, err := sqlitetest.Open(t.TempDir())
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

// The next fixed wake is the first of a loop's times still ahead, on a day
// it comes on, at that clock time whatever daylight saving does (#1898).
func TestNextFixedIsTheFirstTimeAhead(t *testing.T) {
	daily := func(clock, zone string) store.FixedWake { return store.FixedWake{Time: clock, Zone: zone} }
	workdays := store.FixedWake{Time: "07:00", Zone: "Europe/Berlin", Days: []string{"mon", "tue", "wed", "thu", "fri"}}
	for _, row := range []struct {
		name, now string
		wakes     []store.FixedWake
		want      string // "" for none
	}{
		{"none", "2026-12-28T05:00:00Z", nil, ""},
		{"later today", "2026-12-28T05:00:00Z", []store.FixedWake{daily("07:00", "Europe/Berlin")}, "2026-12-28T06:00:00Z"},
		{"at the time itself, the next day's", "2026-12-28T06:00:00Z", []store.FixedWake{daily("07:00", "Europe/Berlin")}, "2026-12-29T06:00:00Z"},
		{"the earliest of two zones", "2026-12-28T05:00:00Z", []store.FixedWake{daily("07:00", "Europe/Berlin"), daily("14:30", "Asia/Tokyo")}, "2026-12-28T05:30:00Z"},
		{"Friday's over: Monday", "2026-12-25T06:30:00Z", []store.FixedWake{workdays}, "2026-12-28T06:00:00Z"},
		{"one weekday, just past: a week on", "2026-12-28T06:00:01Z", []store.FixedWake{{Time: "07:00", Zone: "Europe/Berlin", Days: []string{"mon"}}}, "2027-01-04T06:00:00Z"},
		// Sunday 23:30 UTC is Monday in Tokyo
		{"the weekday is the zone's", "2026-12-27T23:30:00Z", []store.FixedWake{{Time: "09:00", Zone: "Asia/Tokyo", Days: []string{"mon"}}}, "2026-12-28T00:00:00Z"},
		{"clocks go forward: 23h on", "2027-03-27T06:00:00Z", []store.FixedWake{daily("07:00", "Europe/Berlin")}, "2027-03-28T05:00:00Z"},
		{"clocks go back: 25h on", "2026-10-24T05:00:00Z", []store.FixedWake{daily("07:00", "Europe/Berlin")}, "2026-10-25T06:00:00Z"},
		{"a time the clocks skip", "2027-03-28T00:00:00Z", []store.FixedWake{daily("02:30", "Europe/Berlin")}, "2027-03-28T01:30:00Z"},
	} {
		now, err := time.Parse(time.RFC3339, row.now)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if next := nextFixed(row.wakes, now); !next.IsZero() {
			got = next.UTC().Format(time.RFC3339)
		}
		if got != row.want {
			t.Errorf("%s: after %s = %q, want %q", row.name, row.now, got, row.want)
		}
	}
}

// A fixed wake that comes due fires as one, and leaves the loop's own next
// wake where it was. One that came due while the hub was down fires within
// a minute of the start, still as a fixed one (#1898).
func TestAFixedWakeFiresBesideTheLoopsOwn(t *testing.T) {
	db, err := sqlitetest.Open(t.TempDir())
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
	fixed := []store.FixedWake{{Time: "07:00", Zone: "Europe/Berlin", Days: []string{}}}
	if _, err := db.Loops().Edit(ctx, "pacer", store.LoopEdit{FixedWakes: &fixed}); err != nil {
		t.Fatal(err)
	}
	counter := tickCounter{ticked: make(chan string, 8)}
	scheduler := New(db, bus.New(), counter, nil)
	own, missed := time.Now().Add(3*time.Hour).UnixMilli(), time.Now().Add(-time.Hour).UnixMilli()
	if err := db.Schedule().Set(ctx, "pacer", own); err != nil {
		t.Fatal(err)
	}
	if err := db.Schedule().SetFixed(ctx, "pacer", missed); err != nil {
		t.Fatal(err)
	}
	entry := func() *store.ScheduleEntry {
		t.Helper()
		got, err := db.Schedule().Get(ctx, "pacer")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	started := time.Now()
	scheduler.Recover(ctx)
	if got := entry(); got.NextTickAt != own || got.FixedAt < started.UnixMilli() || got.FixedAt > started.Add(61*time.Second).UnixMilli() {
		t.Fatalf("after the start = %+v; want the fixed wake within a minute and the loop's own at %d", got, own)
	}

	if err := db.Schedule().SetFixed(ctx, "pacer", missed); err != nil {
		t.Fatal(err)
	}
	scheduler.fireDue(ctx)
	if len(counter.ticked) != 1 {
		t.Fatalf("%d ticks fired, want one", len(counter.ticked))
	}
	if ticked := <-counter.ticked; ticked != "pacer fixed" {
		t.Errorf("fired %q, want the fixed tick", ticked)
	}
	if got := entry(); got.NextTickAt != own || got.FixedAt <= time.Now().UnixMilli() {
		t.Errorf("after it fired = %+v; want the next fixed wake ahead and the loop's own still at %d", got, own)
	}

	// an edit that takes the times away leaves the loop's own wake, too
	none := []store.FixedWake{}
	if _, err := db.Loops().Edit(ctx, "pacer", store.LoopEdit{FixedWakes: &none}); err != nil {
		t.Fatal(err)
	}
	scheduler.FixedWakesChanged("pacer")
	if got := entry(); got.NextTickAt != own || got.FixedAt != 0 || got.NextWakeAt() != own {
		t.Errorf("with no fixed times = %+v; want the loop's own wake alone, at %d", got, own)
	}
}

// A loop whose own wake and fixed one both came due while the hub was down
// is woken once: the start moves both to the same moment, where they make
// one fixed tick (#1898).
func TestALoopThatMissedBothItsWakesIsWokenOnce(t *testing.T) {
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	loopRecord := store.Loop{
		ID: "pacer", Name: "pacer", Mission: "m", Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed,
		Runtime: store.RuntimeBare, TickIntervalSec: 1800, CreatedAt: 1, UpdatedAt: 1,
	}
	if err := db.Loops().Create(ctx, &loopRecord); err != nil {
		t.Fatal(err)
	}
	fixed := []store.FixedWake{{Time: "07:00", Zone: "Europe/Berlin", Days: []string{}}}
	if _, err := db.Loops().Edit(ctx, "pacer", store.LoopEdit{FixedWakes: &fixed}); err != nil {
		t.Fatal(err)
	}
	miss := func(own, fixed time.Duration) {
		t.Helper()
		if err := db.Schedule().Set(ctx, "pacer", time.Now().Add(-own).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if err := db.Schedule().SetFixed(ctx, "pacer", time.Now().Add(-fixed).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	counter := tickCounter{ticked: make(chan string, 8)}
	scheduler := New(db, bus.New(), counter, nil)

	miss(2*time.Hour, time.Hour)
	started := time.Now().UnixMilli()
	scheduler.Recover(ctx)
	entry, err := db.Schedule().Get(ctx, "pacer")
	if err != nil {
		t.Fatal(err)
	}
	if entry.NextTickAt < started || entry.NextTickAt != entry.FixedAt {
		t.Fatalf("after the start = %+v; want both wakes at one moment ahead", entry)
	}

	// that moment come, without the wait for it
	miss(time.Second, time.Second)
	scheduler.fireDue(ctx)
	scheduler.fireDue(ctx)
	if len(counter.ticked) != 1 {
		t.Fatalf("%d ticks fired, want one", len(counter.ticked))
	}
	if ticked := <-counter.ticked; ticked != "pacer fixed" {
		t.Errorf("fired %q, want the fixed tick", ticked)
	}
}
