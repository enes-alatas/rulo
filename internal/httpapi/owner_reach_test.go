package httpapi

import (
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// A loop's view says whether owner_dm has a person to reach and why not
// (ADR-0075): a loop with no surface reaches nobody, even an owner whose
// Telegram link the store resolved.
func TestOwnerReachSaysWhyNot(t *testing.T) {
	cases := []struct {
		name      string
		loop      store.Loop
		reachable bool
		why       string
	}{
		{"an owner user's allowed link", store.Loop{TGBotToken: "synthetic", OwnerUserID: "u1", OwnerTGUserID: 7}, true, ""},
		{"an unclaimed owner", store.Loop{SlackBotToken: "synthetic", OwnerSlackUserID: "U0SYNTH"}, true, ""},
		{"an owner user with no link", store.Loop{TGBotToken: "synthetic", OwnerUserID: "u1", OwnerReach: store.OwnerNoLink}, false, store.OwnerNoLink},
		{"no owner", store.Loop{TGBotToken: "synthetic"}, false, ownerNone},
		// an account off the loop's surface owns nothing (ADR-0075)
		{"a Telegram loop's leftover Slack account", store.Loop{TGBotToken: "synthetic", OwnerSlackUserID: "U0SYNTH"}, false, ownerNone},
		{"a loop with no surface and a Slack account", store.Loop{OwnerSlackUserID: "U0SYNTH"}, false, ownerNone},
		{"a loop with no surface and an unclaimed owner", store.Loop{OwnerTGUserID: 7}, false, ownerNoSurface},
		{"no surface", store.Loop{OwnerUserID: "u1", OwnerTGUserID: 7}, false, ownerNoSurface},
	}
	for _, row := range cases {
		reachable, why := ownerReach(&row.loop)
		if reachable != row.reachable || why != row.why {
			t.Errorf("%s: reachable %v, why %q; want %v, %q", row.name, reachable, why, row.reachable, row.why)
		}
	}
}
