package loop

import (
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// NextWake is when a finished turn asks the scheduler to wake the loop
// next. Asked false is no usable trailer: the loop's interval applies.
// After is the duration form, which the scheduler clamps to the loop's
// range; At, when set, is a clock-time ask already resolved here, which
// the scheduler takes as it is (#1897).
type NextWake struct {
	Asked bool
	After time.Duration
	At    time.Time
}

// The ways a clock-time ask is not woken as written. Each is told to the
// loop at its next wake, with what the hub did instead (#1897).
const (
	// WakeUnknownZone: the zone is no name the hub can load. The loop's
	// interval applies.
	WakeUnknownZone = "unknown-zone"
	// WakeNoSuchTime: the hour or minute is out of range, such as 25:00.
	// The loop's interval applies.
	WakeNoSuchTime = "no-such-time"
	// WakeSkippedTime: the clocks skip that time on the day it next comes,
	// at a daylight-saving change. The hub wakes the loop where Go's
	// calendar puts it, the same span after the change.
	WakeSkippedTime = "skipped-time"
	// WakeTooSoon: the time is nearer than the loop's shortest wake, which
	// still holds for a clock-time ask. The hub wakes it at the shortest.
	WakeTooSoon = "too-soon"
)

// WakeProblem is a clock-time ask the hub did not wake as written: what
// the loop wrote, why, and what the hub used instead. Used is zero when
// the loop's interval applied; Interval and Shortest are the loop's, for
// the telling.
type WakeProblem struct {
	Asked    string
	Reason   string
	Zone     string
	Used     time.Time
	Interval time.Duration
	Shortest time.Duration
}

// ResolveWake turns a reply's next-wake trailer into the wake the
// scheduler sets, at the end of a turn that ended at now. A duration
// passes through to be clamped as it always was. A clock time is the next
// moment after now that the clock reads it in the named zone, or the
// hub's zone for a bare time: so across a daylight-saving change it is
// still that clock time, 23 or 25 hours after the day before's, and it is
// never more than a day ahead in that zone's calendar. The loop's longest
// wake does not bound it; its shortest still does (#1897). A problem is
// returned when the hub did something other than what was written.
func ResolveWake(ask WakeAsk, ok bool, now time.Time, hubZone *time.Location, minWake, interval time.Duration) (NextWake, *WakeProblem) {
	if !ok {
		return NextWake{}, nil
	}
	if ask.Clock == nil {
		return NextWake{Asked: true, After: ask.After}, nil
	}
	clock := ask.Clock
	problem := func(reason string, used time.Time) *WakeProblem {
		return &WakeProblem{Asked: clock.Text, Reason: reason, Zone: clock.Zone, Used: used, Interval: interval, Shortest: minWake}
	}
	if clock.Hour > 23 || clock.Minute > 59 {
		return NextWake{}, problem(WakeNoSuchTime, time.Time{})
	}
	zone := hubZone
	if clock.Zone != "" {
		loaded, err := time.LoadLocation(clock.Zone)
		if err != nil {
			return NextWake{}, problem(WakeUnknownZone, time.Time{})
		}
		zone = loaded
	}
	at := nextClock(now, clock.Hour, clock.Minute, zone)
	if floor := now.Add(minWake); at.Before(floor) {
		return NextWake{Asked: true, At: floor}, problem(WakeTooSoon, floor.In(zone))
	}
	if local := at.In(zone); local.Hour() != clock.Hour || local.Minute() != clock.Minute {
		return NextWake{Asked: true, At: at}, problem(WakeSkippedTime, local)
	}
	return NextWake{Asked: true, At: at}, nil
}

// nextClock is the first moment after now at which the clock in zone
// reads hour:minute, or where Go's calendar puts that time on a day the
// clocks skip it. A time that comes twice, as the clocks go back, is the
// second.
func nextClock(now time.Time, hour, minute int, zone *time.Location) time.Time {
	local := now.In(zone)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, zone)
	for day := 1; !at.After(now); day++ {
		at = time.Date(local.Year(), local.Month(), local.Day()+day, hour, minute, 0, 0, zone)
	}
	return at
}

// HubZoneName names the hub's own time zone, the one a bare clock-time
// ask means, as the prompt tells it to the loop. It is the IANA name when
// the process can tell it, from TZ or the /etc/localtime link, and
// otherwise the zone's abbreviation with its offset from UTC now.
func HubZoneName() string {
	hubZoneOnce.Do(func() { hubZoneName = zoneName(time.Local, "/etc/localtime", time.Now()) })
	return hubZoneName
}

var (
	hubZoneOnce sync.Once
	hubZoneName string
)

// zoneName is HubZoneName's work, with the zone, its link and the clock
// passed in for the tests. Go names the local zone after TZ when TZ is
// set, UTC when it is empty, and "Local" when it is unset and the zone
// came from the link. A TZ, or a link, that is a file's path is named by
// the part after zoneinfo/, the name a loop can ask for; a path with no
// such part names nothing a loop could load, so the offset says it.
func zoneName(zone *time.Location, localtime string, now time.Time) string {
	name := zone.String()
	if name == "Local" {
		name = ""
		if target, err := filepath.EvalSymlinks(localtime); err == nil {
			name = target
		}
	}
	if strings.HasPrefix(name, "/") {
		_, name, _ = strings.Cut(name, "zoneinfo/")
	}
	if name != "" {
		return name
	}
	abbreviation, offset := now.In(zone).Zone()
	if offset == 0 {
		return "UTC"
	}
	offsetText := now.In(zone).Format("UTC-07:00")
	if abbreviation == "" || strings.HasPrefix(abbreviation, "/") {
		return offsetText
	}
	return abbreviation + ", " + offsetText
}
