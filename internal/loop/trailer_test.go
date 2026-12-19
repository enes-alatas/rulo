package loop

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

func TestParseTrailer(t *testing.T) {
	cases := []struct {
		in   string
		want WakeAsk
		ok   bool
	}{
		{"all done\n[next-wake: 45m]", WakeAsk{After: 45 * time.Minute}, true},
		{"done [NEXT-WAKE: 2h]", WakeAsk{After: 2 * time.Hour}, true},
		{"[next-wake:30s]", WakeAsk{After: 30 * time.Second}, true},
		{"[next-wake: 10 min ]", WakeAsk{After: 10 * time.Minute}, true},
		// a compound duration is the sum of its parts (#1975)
		{"[next-wake: 1h30m]", WakeAsk{After: 90 * time.Minute}, true},
		{"[next-wake: 1h 30m]", WakeAsk{After: 90 * time.Minute}, true},
		{"[next-wake: 2hr15min]", WakeAsk{After: 2*time.Hour + 15*time.Minute}, true},
		{"[next-wake: 1m30s]", WakeAsk{After: 90 * time.Second}, true},
		{"[next-wake: 1h30]", WakeAsk{}, false},
		// too long to be a time.Duration: the longest ask, which the range clamps
		{"[next-wake: 99999999999999999999h]", WakeAsk{After: maxAsk}, true},
		{"[next-wake: 3000000h5m]", WakeAsk{After: maxAsk}, true},
		{"no trailer here", WakeAsk{}, false},
		// trailer buried too deep (not in last 5 lines) is ignored
		{"[next-wake: 5m]\na\nb\nc\nd\ne\nf", WakeAsk{}, false},
		// the clock-time form, with a zone and without (#1897)
		{"report due\n[next-wake: 07:00 Europe/Berlin]",
			WakeAsk{Clock: &ClockAsk{Text: "07:00 Europe/Berlin", Hour: 7, Minute: 0, Zone: "Europe/Berlin"}}, true},
		{"[next-wake:  9:30 ]", WakeAsk{Clock: &ClockAsk{Text: "9:30", Hour: 9, Minute: 30}}, true},
		// out of range is still an ask, told to the loop rather than dropped
		{"[next-wake: 25:00]", WakeAsk{Clock: &ClockAsk{Text: "25:00", Hour: 25}}, true},
		{"[next-wake: 7am]", WakeAsk{}, false},
		{"[next-wake: 07:00 Europe/Berlin extra]", WakeAsk{}, false},
	}
	for _, testCase := range cases {
		got, ok := ParseTrailer(testCase.in)
		if ok != testCase.ok || !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("ParseTrailer(%q) = %+v,%v want %+v,%v", testCase.in, got, ok, testCase.want, testCase.ok)
		}
	}
}

// The doing trailer sets, clears, and sits beside next-wake (#751). It is
// not cut here: the store cuts it, after redaction.
func TestParseDoing(t *testing.T) {
	long := strings.Repeat("é", store.MaxDoing+10)
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"all done\n[next-wake: 45m]\n[doing: implementing #123]", "implementing #123", true},
		{"[DOING:reviewing PR #456] [next-wake: 1h]", "reviewing PR #456", true},
		{"cleared\n[doing: ]", "", true},
		{"cleared\n[doing:]", "", true},
		{"[doing: first]\n[doing: second]", "second", true},
		{"[doing: " + long + " ]", long, true},
		{"no trailer here [next-wake: 5m]", "", false},
		{"[doing: split\nacross lines]", "", false},
		// buried too deep (not in the last 5 lines), as next-wake is
		{"[doing: old]\na\nb\nc\nd\ne\nf", "", false},
	}
	for _, testCase := range cases {
		got, ok := ParseDoing(testCase.in)
		if ok != testCase.ok || got != testCase.want {
			t.Errorf("ParseDoing(%q) = %q,%v want %q,%v", testCase.in, got, ok, testCase.want, testCase.ok)
		}
	}
}

func TestStripTrailer(t *testing.T) {
	if got := StripTrailer("hello\n[next-wake: 45m]"); got != "hello" {
		t.Errorf("StripTrailer = %q", got)
	}
	if got := StripTrailer("plain reply"); got != "plain reply" {
		t.Errorf("StripTrailer = %q", got)
	}
}

func TestClamp(t *testing.T) {
	if Clamp(time.Second, time.Minute, time.Hour) != time.Minute {
		t.Error("clamp below min failed")
	}
	if Clamp(2*time.Hour, time.Minute, time.Hour) != time.Hour {
		t.Error("clamp above max failed")
	}
}
