package httpapi

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// maxFixedWakes bounds a loop's fixed wake times.
const maxFixedWakes = 10

// fixedWakeReq is one fixed wake time as a request gives it.
type fixedWakeReq struct {
	Time string   `json:"time" jsonschema:"the time of day, as HH:MM from 00:00 to 23:59"`
	Zone string   `json:"zone" jsonschema:"its time zone, by its tz database name, such as Europe/Berlin"`
	Days []string `json:"days,omitempty" jsonschema:"the weekdays it comes on, from mon, tue, wed, thu, fri, sat and sun; leave out for every day"`
}

// fixedWakesOf is a request's fixed wake times as the store keeps them, or
// why the hub refuses the list, "" when it doesn't.
func fixedWakesOf(asked []fixedWakeReq) ([]store.FixedWake, string) {
	if len(asked) > maxFixedWakes {
		return nil, fmt.Sprintf("a loop has at most %d fixed wake times, and this list has %d", maxFixedWakes, len(asked))
	}
	wakes := make([]store.FixedWake, 0, len(asked))
	for _, wake := range asked {
		clock, err := time.Parse("15:04", wake.Time)
		if err != nil {
			return nil, fmt.Sprintf("fixed wake time %q is no time of day: give it as HH:MM, from 00:00 to 23:59", wake.Time)
		}
		// "" and Local load, as UTC and the hub's own zone, but name none
		if _, err := time.LoadLocation(wake.Zone); err != nil || wake.Zone == "" || wake.Zone == "Local" {
			return nil, fmt.Sprintf("the hub knows no time zone called %q, given for the fixed wake time %s: name one from the tz database, such as Europe/Berlin",
				wake.Zone, wake.Time)
		}
		for _, day := range wake.Days {
			if !slices.Contains(store.WeekdayNames, day) {
				return nil, fmt.Sprintf("%q, given for the fixed wake time %s, is no weekday: use %s", day, wake.Time, strings.Join(store.WeekdayNames, ", "))
			}
		}
		days := slices.DeleteFunc(slices.Clone(store.WeekdayNames), func(day string) bool { return !slices.Contains(wake.Days, day) })
		if len(days) == len(store.WeekdayNames) {
			days = []string{}
		}
		wakes = append(wakes, store.FixedWake{Time: clock.Format("15:04"), Zone: wake.Zone, Days: days})
	}
	return wakes, ""
}
