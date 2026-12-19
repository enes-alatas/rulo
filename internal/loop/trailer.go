package loop

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// trailerRe is the next-wake trailer in either form: a duration,
// [next-wake: 45m] or [next-wake: 1h30m], or a clock time with an
// optional zone, [next-wake: 07:00 Europe/Berlin] (#1897).
var trailerRe = regexp.MustCompile(`(?i)\[next-wake:\s*(?:((?:\d+\s*(?:min|hr|s|m|h)\s*)+)|(\d{1,2}):(\d{2})(?:\s+([^\s\]]+))?)\s*\]`)

// durationPartRe is one amount and unit of a duration ask: a compound
// one, 1h30m or 1h 30m, has more than one (#1975).
var durationPartRe = regexp.MustCompile(`(?i)(\d+)\s*(min|hr|s|m|h)`)

// maxAsk bounds a duration ask before the loop's range clamps it, so a
// long one cannot overflow time.Duration.
const maxAsk = 1000 * time.Hour

// WakeAsk is what a next-wake trailer asks for: After for the duration
// form, or Clock for the clock-time form.
type WakeAsk struct {
	After time.Duration
	Clock *ClockAsk
}

// ClockAsk is a clock-time ask as written. Hour and Minute are not
// checked here, so 25:00 reaches ResolveWake and is told to the loop
// rather than read as no trailer; Zone is "" for the hub's own zone.
type ClockAsk struct {
	Text         string
	Hour, Minute int
	Zone         string
}

// ParseTrailer scans the last few lines of a reply for a next-wake
// trailer, [next-wake: 45m] or [next-wake: 07:00 Europe/Berlin]. Returns
// what it asks for and whether one was found; the first counts.
func ParseTrailer(text string) (WakeAsk, bool) {
	match := trailerRe.FindStringSubmatch(replyTail(text))
	if match == nil {
		return WakeAsk{}, false
	}
	if match[1] == "" {
		hour, _ := strconv.Atoi(match[2])
		minute, _ := strconv.Atoi(match[3])
		text := match[2] + ":" + match[3]
		if match[4] != "" {
			text += " " + match[4]
		}
		return WakeAsk{Clock: &ClockAsk{Text: text, Hour: hour, Minute: minute, Zone: match[4]}}, true
	}
	var after time.Duration
	for _, part := range durationPartRe.FindAllStringSubmatch(match[1], -1) {
		unit := time.Hour
		switch strings.ToLower(part[2]) {
		case "s":
			unit = time.Second
		case "m", "min":
			unit = time.Minute
		}
		amount, err := strconv.Atoi(part[1])
		if err != nil || amount > int(maxAsk/unit) {
			return WakeAsk{After: maxAsk}, true
		}
		after = min(after+time.Duration(amount)*unit, maxAsk)
	}
	return WakeAsk{After: after}, true
}

// doingRe is the [doing: …] trailer: what the loop says it is working on
// (#751). The value runs to the closing bracket, on one line.
var doingRe = regexp.MustCompile(`(?i)\[doing:([^\]\n]*)\]`)

// ParseDoing scans the last few lines of a reply for a [doing: …] trailer,
// as ParseTrailer does for next-wake. It returns the value trimmed and
// whether there was one: "" with true clears the doing, and no trailer
// leaves it as it was. When a reply carries more than one, the last counts.
// The value is not cut here: the store cuts it to store.MaxDoing after it
// is redacted, so a long secret is never split before it can match.
func ParseDoing(text string) (string, bool) {
	matches := doingRe.FindAllStringSubmatch(replyTail(text), -1)
	if matches == nil {
		return "", false
	}
	return strings.TrimSpace(matches[len(matches)-1][1]), true
}

// replyTail is the last few lines of a reply, where its trailers are.
func replyTail(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(len(lines)-5, 0):], "\n")
}

// StripTrailer removes the trailer from a reply for display.
func StripTrailer(text string) string {
	return strings.TrimSpace(trailerRe.ReplaceAllString(text, ""))
}

// Clamp bounds a requested wake duration to [min, max].
func Clamp(duration, min, max time.Duration) time.Duration {
	if duration < min {
		return min
	}
	if duration > max {
		return max
	}
	return duration
}
