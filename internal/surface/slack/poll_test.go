package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// A click in a single-choice poll picks its option, or takes it back when
// it was the one picked; in a multiple-choice poll it toggles its option.
func TestAClickIsTheVotersWholeChoice(t *testing.T) {
	single, multiple := &store.Poll{Options: []string{"a", "b", "c"}}, &store.Poll{Options: []string{"a", "b", "c"}, Multiple: true}
	cases := []struct {
		poll    *store.Poll
		current []int
		option  int
		want    []int
	}{
		{single, nil, 1, []int{1}},
		{single, []int{0}, 1, []int{1}},
		{single, []int{1}, 1, []int{}},
		{multiple, nil, 2, []int{2}},
		{multiple, []int{0}, 2, []int{0, 2}},
		{multiple, []int{0, 2}, 0, []int{2}},
		{multiple, []int{2}, 2, []int{}},
	}
	for _, c := range cases {
		current := slices.Clone(c.current)
		if got := clickedChoice(c.poll, current, c.option); !slices.Equal(got, c.want) || got == nil {
			t.Errorf("multiple=%v, had %v, clicked %d: %v, want %v", c.poll.Multiple, c.current, c.option, got, c.want)
		}
		if !slices.Equal(current, c.current) {
			t.Errorf("the click changed the choice it was given: %v, was %v", current, c.current)
		}
	}
}

// A poll's post is the question, then each option with the hub's count and
// a button while the poll is open; the close takes the buttons away.
func TestAPollPostShowsTheCounts(t *testing.T) {
	poll := &store.Poll{MessageID: 7, Options: []string{"ship <now>", "wait"}}
	votes := []*store.Vote{{Choice: []int{0}}, {Choice: []int{0}}, {Choice: []int{}}}
	render := func() string {
		encoded, _ := json.Marshal(pollBlocks("ship friday?", poll, votes))
		return string(encoded)
	}
	open := render()
	for _, want := range []string{`"ship friday?"`, "ship \\u0026lt;now\\u0026gt;  `2`", "wait  `0`",
		`"block_id":"rulo_option_0"`, `"action_id":"rulo_vote_0","text":{"text":"Vote"`, `"action_id":"rulo_vote_1"`, "Pick one option."} {
		if !strings.Contains(open, want) {
			t.Errorf("the open poll's post lacks %s: %s", want, open)
		}
	}
	poll.ClosedAt = 100
	closed := render()
	if strings.Contains(closed, "rulo_vote_") || !strings.Contains(closed, "Poll closed.") || !strings.Contains(closed, "`2`") {
		t.Errorf("the closed poll's post: %s", closed)
	}
}

// A click on a poll's button reaches the hub as the voter's vote, past
// the sender gate; a stranger's is no one's. A click on a poll the hub has
// closed leaves the tally alone and redraws the post closed.
func TestAClickOnAPollIsAVote(t *testing.T) {
	adapter, db, _ := inboundFixture(t)
	ctx := context.Background()
	msg := &store.Message{Origin: store.OriginLoop, FromLoopID: "loop_terra", Conversation: store.ConversationGroup, Channel: "fleet",
		Text: "ship friday?", SlackChannelID: "C0FLEET", SlackTS: "1.7"}
	if err := db.Messages().Insert(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := db.Polls().Create(ctx, &store.Poll{MessageID: msg.ID, Options: []string{"yes", "no"}}); err != nil {
		t.Fatal(err)
	}
	heard := &link{loopID: "loop_terra", pollEdits: make(chan struct{}, 1)}
	clickAs := func(action, user, option string) {
		payload, _ := json.Marshal(map[string]any{"type": "block_actions", "user": map[string]any{"id": user},
			"container": map[string]any{"type": "message", "channel_id": "C0FLEET", "message_ts": "1.7"},
			"actions":   []map[string]any{{"action_id": action + option, "value": option}}})
		adapter.ingestInteraction(ctx, heard, payload)
	}
	click := func(user, option string) { clickAs("rulo_vote_", user, option) }
	tally := func() map[string][]int {
		votes, err := db.Polls().Votes(ctx, []int64{msg.ID})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]int{}
		for _, vote := range votes {
			out[vote.VoterKey] = vote.Choice
		}
		return out
	}

	click("U0STRANGER", "0")
	click("U0ALICE", "1")
	if got := tally(); len(got) != 1 || !slices.Equal(got["slack:U0ALICE"], []int{1}) {
		t.Fatalf("tally %v, want alice's vote for option 1 alone", got)
	}
	click("U0ALICE", "1")
	if got := tally(); !slices.Equal(got["slack:U0ALICE"], []int{}) {
		t.Fatalf("a second click on alice's pick left %v, want it taken back", got)
	}
	// a button on a poll posted before the rename (ADR-0074)
	clickAs("spool_vote_", "U0ALICE", "0")
	if got := tally(); !slices.Equal(got["slack:U0ALICE"], []int{0}) {
		t.Fatalf("a click on a poll posted before the rename left %v, want alice's vote for option 0", got)
	}
	clickAs("spool_vote_", "U0ALICE", "0")

	if _, err := db.Polls().Close(ctx, msg.ID, 100); err != nil {
		t.Fatal(err)
	}
	click("U0ALICE", "0")
	if got := tally(); !slices.Equal(got["slack:U0ALICE"], []int{}) {
		t.Fatalf("a click after the close changed the tally to %v", got)
	}
	if pollID, ok := heard.nextPollDue(); !ok || pollID != msg.ID {
		t.Fatalf("a click after the close left no redraw due (%d, %v)", pollID, ok)
	}
}

// A click or a reaction from a sender who is not allowed is dropped before
// anything it would cause: a click on a closed poll redraws nothing, and a
// reaction looks up no message. Each sender is logged once with a count,
// not once an event (#788).
func TestANotAllowedSendersClickAndReactionAreDroppedFirst(t *testing.T) {
	var logged bytes.Buffer
	adapter, db, _ := inboundFixtureLogging(t, &logged)
	ctx := context.Background()
	if err := db.SlackSenders().Create(ctx, &store.SlackSender{SlackUserID: "U0TRUDY", TeamID: "T0ACME",
		Username: "trudy", Status: store.SenderBlocked, CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	msg := &store.Message{Origin: store.OriginLoop, FromLoopID: "loop_terra", Conversation: store.ConversationGroup, Channel: "fleet",
		Text: "ship friday?", SlackChannelID: "C0FLEET", SlackTS: "1.7"}
	if err := db.Messages().Insert(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := db.Polls().Create(ctx, &store.Poll{MessageID: msg.ID, Options: []string{"yes", "no"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Polls().Close(ctx, msg.ID, 100); err != nil {
		t.Fatal(err)
	}
	heard := &link{loopID: "loop_terra", pollEdits: make(chan struct{}, 1)}
	for _, user := range []string{"U0MALLORY", "U0TRUDY", "U0TRUDY"} {
		payload, _ := json.Marshal(map[string]any{"type": "block_actions", "user": map[string]any{"id": user},
			"container": map[string]any{"type": "message", "channel_id": "C0FLEET", "message_ts": "1.7"},
			"actions":   []map[string]any{{"action_id": voteAction + "0", "value": "0"}}})
		adapter.ingestInteraction(ctx, heard, payload)
		reaction := messageEvent{Type: "reaction_added", User: user, Reaction: "thumbsup"}
		reaction.Item.Type, reaction.Item.Channel, reaction.Item.TS = "message", "C0FLEET", "1.7"
		adapter.ingestReaction(ctx, heard, reaction)
	}
	if pollID, ok := heard.nextPollDue(); ok {
		t.Fatalf("a click on a closed poll from a sender who is not allowed left a redraw of %d due", pollID)
	}
	if reactions, err := db.Reactions().ListByMessages(ctx, []int64{msg.ID}); err != nil || len(reactions) != 0 {
		t.Fatalf("reactions %+v (%v), want none", reactions, err)
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "events from a stranger ignored") || !strings.Contains(lines[0], "sender=slack:U0MALLORY") ||
		!strings.Contains(lines[1], "events from a blocked sender ignored") || !strings.Contains(lines[1], "sender=slack:U0TRUDY") {
		t.Fatalf("the log = %q; want one line for the stranger and one for the blocked sender", lines)
	}
}
