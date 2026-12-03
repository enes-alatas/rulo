//go:build integration

package itest

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/spool/internal/datadir"
	"github.com/enes-alatas/spool/internal/route"
)

// pushClick sends a click on a poll's button down app's connection, as
// Slack sends a block_actions payload in an interactive envelope.
func (slack *fakeSlack) pushClick(t *testing.T, app, user, channel, ts string, option int) {
	t.Helper()
	slack.push(t, app, map[string]any{"type": "interactive",
		"envelope_id":              fmt.Sprintf("%s:click:%s:%s:%d:%d", app, user, ts, option, time.Now().UnixNano()),
		"accepts_response_payload": false,
		"payload": map[string]any{"type": "block_actions", "user": map[string]any{"id": user, "team_id": "T0ACME"},
			"container": map[string]any{"type": "message", "channel_id": channel, "message_ts": ts},
			"actions": []map[string]any{{"type": "button", "action_id": fmt.Sprintf("spool_vote_%d", option),
				"value": fmt.Sprint(option)}}}})
}

// updatesOf is the chat.update calls apps made on the post Slack knows as ts.
func (slack *fakeSlack) updatesOf(ts string) []slackPost {
	slack.mu.Lock()
	defer slack.mu.Unlock()
	var out []slackPost
	for _, update := range slack.updates {
		if update.TS == ts {
			out = append(out, update)
		}
	}
	return out
}

// A loop's poll goes out on Slack as its app's post with a button per
// option. Each click an allowed person makes reaches the hub's tally as
// their whole choice, and the app redraws the counts; a stranger's click
// is no one's. When its close time comes the hub closes the poll and the
// app draws it closed, without buttons; a click still made then redraws it
// closed and changes nothing (ADR-0041).
func TestSlackPollCarriesVotesToTheHub(t *testing.T) {
	t.Parallel()
	srv, slack := startSlackFleet(t)
	slack.pushMessage(t, slackAppToken, "channel", slackChannel, slackOperator, "morning", "1727600000.000010")
	srv.waitRoom("terra", slackChannel)
	terra := mcpSession(t, srv, hubMCPToken(t, srv, "terra"))
	const question = "@milo ship on friday?"

	if res := callSend(t, terra, map[string]any{"destination": "channel:fleet", "text": question,
		"poll": map[string]any{"options": []string{"yes", "no"}}}); res.IsError {
		t.Fatalf("poll refused: %s", resultText(res))
	}
	asked := srv.waitGroupMessage(question, func(activityMessage) bool { return true })
	db, err := sql.Open("sqlite", "file:"+datadir.DBPath(srv.dataDir)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	post := slack.waitPost(t, "ship on friday?")
	if post.Token != slackBotToken || post.Channel != slackChannel ||
		!strings.Contains(post.Blocks, `"action_id":"spool_vote_0"`) || !strings.Contains(post.Blocks, `"action_id":"spool_vote_1"`) {
		t.Fatalf("posted %+v, want terra's post with a button per option", post)
	}

	person := "slack:" + slackOperator
	choiceOf := func() string {
		var choice string
		_ = db.QueryRow(`SELECT choice FROM votes WHERE poll_id=? AND voter_key=?`, asked.ID, person).Scan(&choice)
		return choice
	}
	redrawnWith := func(want ...string) func() bool {
		return func() bool {
			updates := slack.updatesOf(post.TS)
			if len(updates) == 0 {
				return false
			}
			last := updates[len(updates)-1].Blocks
			for _, w := range want {
				if !strings.Contains(last, w) {
					return false
				}
			}
			return true
		}
	}
	// The fake stores the post before the hub reads Slack's answer and
	// records its ts, and a click on a ts the hub doesn't hold yet is
	// dropped, once (#604). A person can't click before then; the test can.
	eventually(t, "the hub holding the post's ts", func() bool {
		var held int
		_ = db.QueryRow(`SELECT count(*) FROM messages WHERE slack_channel_id=? AND slack_ts=?`, slackChannel, post.TS).Scan(&held)
		return held == 1
	})
	slack.pushClick(t, slackAppToken, "U0STRANGER", slackChannel, post.TS, 0)
	slack.pushClick(t, slackAppToken, slackOperator, slackChannel, post.TS, 1)
	eventually(t, "the operator's vote tallied", func() bool { return choiceOf() == "[1]" })
	eventually(t, "the counts redrawn", redrawnWith("yes  `0`", "no  `1`", "spool_vote_0"))
	var voters int
	if err := db.QueryRow(`SELECT count(*) FROM votes WHERE poll_id=?`, asked.ID).Scan(&voters); err != nil || voters != 1 {
		t.Fatalf("%d voters tallied (%v), want the operator alone: a stranger's click is no one's", voters, err)
	}

	// The close time comes now, and the hub's next look closes the poll.
	if _, err := db.Exec(`UPDATE polls SET closes_at=? WHERE message_id=?`, time.Now().UnixMilli(), asked.ID); err != nil {
		t.Fatal(err)
	}
	closedDrawn := func() bool {
		return redrawnWith("Poll closed.", "no  `1`")() && !redrawnWith("spool_vote_")()
	}
	within(t, route.PollCloseInterval+10*time.Second, "the hub's close drawn on Slack", closedDrawn)
	redraws := len(slack.updatesOf(post.TS))

	// A click Slack still delivers means the app missed the close: it
	// draws the poll closed again, and the tally stands.
	slack.pushClick(t, slackAppToken, slackOperator, slackChannel, post.TS, 0)
	eventually(t, "a click after the close redrawing the poll closed", func() bool {
		return len(slack.updatesOf(post.TS)) > redraws && closedDrawn()
	})
	if choice := choiceOf(); choice != "[1]" {
		t.Fatalf("a click after the close changed the tally to %s", choice)
	}
}
