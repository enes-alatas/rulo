package loop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

// A clock-time ask wakes the loop the next time the clock reads that time
// in the zone, past the loop's longest wake, and a daylight-saving change
// between asks keeps it at that clock time rather than 24 hours on (#1897).
func TestResolveWakeAtAClockTime(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	tokyo := mustZone(t, "Asia/Tokyo")
	ask := func(text string) WakeAsk {
		t.Helper()
		parsed, ok := ParseTrailer("done\n[next-wake: " + text + "]")
		if !ok || parsed.Clock == nil {
			t.Fatalf("%q parsed as %+v, %v", text, parsed, ok)
		}
		return parsed
	}
	cases := []struct {
		name  string
		ask   string
		ended time.Time
		hub   *time.Location
		want  time.Time
	}{
		{"the next morning", "07:00 Europe/Berlin",
			time.Date(2026, 12, 11, 21, 10, 0, 0, berlin), time.UTC,
			time.Date(2026, 12, 12, 7, 0, 0, 0, berlin)},
		{"later the same day", "23:30 Europe/Berlin",
			time.Date(2026, 12, 11, 21, 10, 0, 0, berlin), time.UTC,
			time.Date(2026, 12, 11, 23, 30, 0, 0, berlin)},
		{"the clock reads it now, so tomorrow", "21:10 Europe/Berlin",
			time.Date(2026, 12, 11, 21, 10, 30, 0, berlin), time.UTC,
			time.Date(2026, 12, 12, 21, 10, 0, 0, berlin)},
		{"clocks go forward overnight: 23 hours on", "07:00 Europe/Berlin",
			time.Date(2027, 3, 27, 7, 0, 5, 0, berlin), time.UTC,
			time.Date(2027, 3, 28, 7, 0, 0, 0, berlin)},
		// 02:30 comes twice in Berlin on 2027-10-31, in CEST and then in
		// CET: time.Date does not promise which, so the second is pinned
		{"a time the clocks repeat is the second", "02:30 Europe/Berlin",
			time.Date(2027, 10, 30, 12, 0, 0, 0, berlin), time.UTC,
			time.Date(2027, 10, 31, 1, 30, 0, 0, time.UTC)},
		{"clocks go back overnight: 25 hours on", "07:00 Europe/Berlin",
			time.Date(2027, 10, 30, 7, 0, 5, 0, berlin), time.UTC,
			time.Date(2027, 10, 31, 7, 0, 0, 0, berlin)},
		{"a bare time is the hub's zone", "07:00",
			time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), tokyo,
			time.Date(2026, 12, 12, 7, 0, 0, 0, tokyo)},
		{"a single-digit hour", "7:05 Asia/Tokyo",
			time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), time.UTC,
			time.Date(2026, 12, 12, 7, 5, 0, 0, tokyo)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			wake, problem := ResolveWake(ask(testCase.ask), true, testCase.ended, testCase.hub, 5*time.Minute, 30*time.Minute)
			if problem != nil {
				t.Fatalf("problem %+v", *problem)
			}
			if !wake.Asked || !wake.At.Equal(testCase.want) {
				t.Fatalf("wake = %+v, want at %s", wake, testCase.want)
			}
		})
	}

	spring := time.Date(2027, 3, 28, 7, 0, 0, 0, berlin).Sub(time.Date(2027, 3, 27, 7, 0, 0, 0, berlin))
	autumn := time.Date(2027, 10, 31, 7, 0, 0, 0, berlin).Sub(time.Date(2027, 10, 30, 7, 0, 0, 0, berlin))
	if spring != 23*time.Hour || autumn != 25*time.Hour {
		t.Fatalf("the cases above do not cross a change: %s and %s", spring, autumn)
	}
}

// What the hub could not wake as written is told, with what it used
// instead: never silently something else (#1897).
func TestResolveWakeProblems(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	ended := time.Date(2027, 3, 27, 12, 0, 0, 0, berlin)
	cases := []struct {
		trailer string
		reason  string
		wake    NextWake
		used    time.Time
	}{
		{"07:00 Mars/Olympus", WakeUnknownZone, NextWake{}, time.Time{}},
		{"07:00 ../../etc/passwd", WakeUnknownZone, NextWake{}, time.Time{}},
		{"25:00", WakeNoSuchTime, NextWake{}, time.Time{}},
		{"07:60 Europe/Berlin", WakeNoSuchTime, NextWake{}, time.Time{}},
		// 02:30 never comes in Berlin on 2027-03-28
		{"02:30 Europe/Berlin", WakeSkippedTime,
			NextWake{Asked: true, At: time.Date(2027, 3, 28, 3, 30, 0, 0, berlin)},
			time.Date(2027, 3, 28, 3, 30, 0, 0, berlin)},
		{"12:02 Europe/Berlin", WakeTooSoon,
			NextWake{Asked: true, At: ended.Add(5 * time.Minute)},
			ended.Add(5 * time.Minute)},
	}
	for _, testCase := range cases {
		ask, ok := ParseTrailer("[next-wake: " + testCase.trailer + "]")
		if !ok {
			t.Fatalf("%q is no trailer", testCase.trailer)
		}
		wake, problem := ResolveWake(ask, ok, ended, time.UTC, 5*time.Minute, 30*time.Minute)
		if problem == nil || problem.Reason != testCase.reason || problem.Asked != testCase.trailer {
			t.Fatalf("%q: problem %+v, want %s", testCase.trailer, problem, testCase.reason)
		}
		if wake.Asked != testCase.wake.Asked || !wake.At.Equal(testCase.wake.At) || !problem.Used.Equal(testCase.used) {
			t.Fatalf("%q: wake %+v used %s, want %+v used %s", testCase.trailer, wake, problem.Used, testCase.wake, testCase.used)
		}
		if problem.Interval != 30*time.Minute || problem.Shortest != 5*time.Minute {
			t.Fatalf("%q: problem %+v does not carry the loop's interval and shortest wake", testCase.trailer, problem)
		}
	}
}

// A duration ask passes through as it always did, for the scheduler to
// clamp, and no trailer is no ask.
func TestResolveWakeDuration(t *testing.T) {
	ask, ok := ParseTrailer("[next-wake: 45m]")
	if wake, problem := ResolveWake(ask, ok, time.Now(), time.UTC, time.Minute, time.Hour); problem != nil ||
		wake != (NextWake{Asked: true, After: 45 * time.Minute}) {
		t.Fatalf("45m: %+v, %+v", wake, problem)
	}
	ask, ok = ParseTrailer("no trailer")
	if wake, problem := ResolveWake(ask, ok, time.Now(), time.UTC, time.Minute, time.Hour); problem != nil || wake.Asked {
		t.Fatalf("none: %+v, %+v", wake, problem)
	}
}

// The prompt names the hub's zone: Go's own name for it when TZ named it,
// the zone the /etc/localtime link points at otherwise, and the
// abbreviation and offset when neither says.
func TestZoneName(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if got := zoneName(mustZone(t, "Asia/Tokyo"), "/nonexistent", now); got != "Asia/Tokyo" {
		t.Errorf("named zone: %q", got)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "zoneinfo", "Europe", "Berlin")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "localtime")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	local := time.FixedZone("Local", 3600)
	if got := zoneName(local, link, now); got != "Europe/Berlin" {
		t.Errorf("linked zone: %q", got)
	}
	if got := zoneName(local, filepath.Join(dir, "none"), now); got != "Local, UTC+01:00" {
		t.Errorf("unnamed zone: %q", got)
	}
	// TZ set to a file's path names the zone after the part a loop can ask for
	if got := zoneName(time.FixedZone("/usr/share/zoneinfo/Europe/Berlin", 3600), link, now); got != "Europe/Berlin" {
		t.Errorf("TZ as a path: %q", got)
	}
	if got := zoneName(time.FixedZone("/opt/zones/berlin", 3600), link, now); got != "UTC+01:00" {
		t.Errorf("TZ as a path outside zoneinfo: %q", got)
	}
	if got := zoneName(time.FixedZone("Local", 0), filepath.Join(dir, "none"), now); got != "UTC" {
		t.Errorf("unnamed zone at UTC: %q", got)
	}
}
