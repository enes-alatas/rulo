//go:build integration

package itest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A loop handing out work in a channel no surface carries is not held to
// the storm guard's limit on answers, since no loop woke the turns it hands
// out from (ADR-0025, #1971), and past the guard's hard cap it is told in
// the same turn which loops its message did not reach and why, beside the
// message's ref (#1969). Before, the answer was the ref alone: the hub
// reported a send that reached nobody as sent, and the loop kept posting
// into nothing.
func TestAStormDropIsNamedInTheSendsAnswer(t *testing.T) {
	t.Parallel()
	// after its creation tick, each of lead's turns sends ten messages to
	// crew, the per-turn cap, so its seventh turn crosses the hard cap
	send := `!send {"destination":"channel:fleet","text":"@crew take the next item"} `
	hub := startServer(t, t.TempDir())
	hub.createLoop("lead", map[string]any{"workspace_path": workspaceWithScript(t, "!ctx 0\n"+strings.Repeat(send, 10)+"\n")})
	hub.createLoop("crew", nil)
	hub.waitState("lead", "asleep", 20*time.Second)

	handOut := func() []string {
		t.Helper()
		since := time.Now().UnixMilli()
		hub.message("lead", "hand out the next items")
		got := hub.waitTurn("lead", 60*time.Second, func(got turn) bool {
			return got.EndedAt >= since && strings.HasPrefix(got.ResultText, "sent ")
		})
		lines := strings.Split(strings.TrimSpace(got.ResultText), "\n")
		if len(lines) != 10 {
			t.Fatalf("lead's turn answered %q, want ten sends", got.ResultText)
		}
		return lines
	}

	var answers []string
	for range 7 {
		answers = append(answers, handOut()...)
	}
	for i, line := range answers {
		var answer struct {
			Ref        string   `json:"ref"`
			Dropped    []string `json:"dropped"`
			DroppedWhy string   `json:"dropped_why"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "sent ")), &answer); err != nil {
			t.Fatalf("send %d answered %q: %v", i+1, line, err)
		}
		if answer.Ref == "" {
			t.Errorf("send %d answered %q, want its ref", i+1, line)
		}
		dropped := i+1 > stormHardCap
		switch {
		case !dropped && (len(answer.Dropped) != 0 || answer.DroppedWhy != ""):
			t.Errorf("send %d, within the cap, answered %q, want no drop", i+1, line)
		case dropped && (len(answer.Dropped) != 1 || answer.Dropped[0] != "crew"):
			t.Errorf("send %d, past the cap, answered %q, want crew dropped", i+1, line)
		case dropped && (!strings.Contains(answer.DroppedWhy, "storm guard") || !strings.Contains(answer.DroppedWhy, "60 messages an hour")):
			t.Errorf("send %d, past the cap, says why %q, want the storm guard's hard cap named", i+1, answer.DroppedWhy)
		}
	}

	// the drop is on lead's timeline too, as the room shows it, naming
	// the limit
	if !hub.hasEvent("lead", "storm_drop", 10*time.Second) {
		t.Fatal("no storm_drop event on lead's timeline")
	}
	for _, event := range hub.eventsQuery("lead", "limit=500") {
		if event.Subtype == "storm_drop" && !strings.Contains(event.Payload, `"limit":"hard_cap"`) {
			t.Errorf("storm_drop %s, want the hard cap named", event.Payload)
		}
	}
}
