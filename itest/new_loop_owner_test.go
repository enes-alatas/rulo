//go:build integration

package itest

import (
	"encoding/json"
	"net/http"
	"testing"
)

// newLoop is a create's body with the harness's fast-test defaults.
func newLoop(name string, extra map[string]any) map[string]any {
	body := map[string]any{"name": name, "mission": "integration test loop", "tick_interval_sec": 3600,
		"min_wake_sec": 60, "idle_timeout_sec": 2}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

// A new loop is owned by a user (ADR-0075): the signed-in user who creates
// it, on a loop with no surface and on a Slack loop alike; the user an
// admin's create names; and, for the operator token, the hub's earliest
// owner, "admin". A name that isn't a user is refused and makes no loop.
func TestANewLoopIsOwnedByAUser(t *testing.T) {
	t.Parallel()
	slack := startFakeSlack(t)
	slack.addApp(slackBotToken, slackAppToken, terraBot)
	srv := startSlackServer(t, slack)
	ada := srv.signedInAs("ada", "admin")
	srv.signedInAs("mia", "member")

	for _, create := range []struct {
		name, owner string
		extra       map[string]any
	}{
		{"plain", "ada", nil},
		{"slacky", "ada", slackPair(slackAppToken, slackBotToken)},
		{"named", "mia", map[string]any{"owner": "mia"}},
	} {
		if resp, body := srv.asCookie("POST", "/api/loops", ada, newLoop(create.name, create.extra)); resp.StatusCode != http.StatusCreated {
			t.Fatalf("ada's create of %s = %d %s", create.name, resp.StatusCode, body)
		}
		if got := srv.loop(create.name).OwnerUser; got != create.owner {
			t.Errorf("%s is owned by %q, want %s", create.name, got, create.owner)
		}
	}

	resp, body := srv.asCookie("POST", "/api/loops", ada, newLoop("ghostly", map[string]any{"owner": "ghost"}))
	var refusal struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &refusal)
	if resp.StatusCode != http.StatusBadRequest || refusal.Code != "unknown_user" {
		t.Errorf("a create naming no user = %d %s, want 400 unknown_user", resp.StatusCode, body)
	}
	if resp, _ := srv.do("GET", "/api/loops/ghostly", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the refused create left a loop: GET ghostly = %d", resp.StatusCode)
	}

	srv.createLoop("bytoken", map[string]any{"fleet": false})
	if got := srv.loop("bytoken").OwnerUser; got != "admin" {
		t.Errorf("the operator token's loop is owned by %q, want the hub's earliest owner, admin", got)
	}
}

// Allowing a sender makes nobody a loop's owner (ADR-0075): a loop keeps the
// user it was created with, and one owned by a user with no link stays so.
func TestAllowingASenderOwnsNoLoop(t *testing.T) {
	t.Parallel()
	operator := user{ID: 5151, First: "Operator", Username: "operator"}
	srv, _ := startTelegramFleet(t, operator)
	srv.signedInAs("mia", "member")
	srv.mustJSON("POST", "/api/loops", newLoop("kept", map[string]any{"owner": "mia"}), nil)

	stranger := user{ID: 6262, First: "Stranger", Username: "stranger"}
	srv.allowLegacySender(stranger)

	for name, owner := range map[string]string{"alpha": "admin", "beta": "admin", "kept": "mia"} {
		if view := srv.loop(name); view.OwnerUser != owner || srv.reachedTG(name) == stranger.ID {
			t.Errorf("after the allow %s is owned by %q (Telegram %d), want %s", name, view.OwnerUser, srv.reachedTG(name), owner)
		}
	}
}
