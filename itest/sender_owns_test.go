//go:build integration

package itest

import (
	"context"
	"slices"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// Each sender row names the loops the sender holds as an unclaimed owner,
// so Settings → Access needs no chat account id from the loop view
// (#1987): a sender owns a loop whose claim is theirs on the loop's own
// surface, not one whose row keeps their account off it, and owns no loop
// once a user owns it.
func TestSenderRowsNameTheLoopsTheyOwnUnclaimed(t *testing.T) {
	t.Parallel()
	slack := startFakeSlack(t)
	slack.addApp(slackBotToken, slackAppToken, terraBot)
	tg := startFakeTelegram(t, "alpha")
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare",
		"--slack-api-base", slack.srv.URL, "--telegram-api-base", tg.srv.URL)
	hub.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})
	hub.createLoop("terra", slackPair(slackAppToken, slackBotToken))

	hub.allowLegacySender(user{ID: 8181, First: "Legacy", Username: "legacy"}, "alpha")
	hub.allowLegacySender(user{ID: 8182, First: "Bystander"})
	db, err := sqlite.Open(datadir.DBPath(hub.dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SlackSenders().Create(context.Background(), &store.SlackSender{SlackUserID: "U0OWNER",
		TeamID: "T0ACME", Display: "Owner", Status: store.SenderAllowed, FirstSeenVia: "dm:terra"}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := openHubDB(hub.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE loops SET owner_user_id=NULL, owner_slack_user_id='U0OWNER', owner_tg_user_id=8182
		WHERE name='terra'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	tgOwns := func() map[int64][]string {
		var rows []struct {
			TGUserID int64    `json:"tg_user_id"`
			Owns     []string `json:"owns"`
		}
		hub.mustJSON("GET", "/api/telegram/senders", nil, &rows)
		owns := map[int64][]string{}
		for _, row := range rows {
			if row.Owns == nil {
				t.Fatalf("Telegram sender %d: owns is null; want an array", row.TGUserID)
			}
			owns[row.TGUserID] = row.Owns
		}
		return owns
	}
	if owns := tgOwns(); !slices.Equal(owns[8181], []string{"alpha"}) || len(owns[8182]) != 0 {
		t.Fatalf("Telegram owns = %v; want 8181 owning alpha, 8182 nothing: its account on terra is off terra's surface", owns)
	}

	var slackRows []struct {
		SlackUserID string   `json:"slack_user_id"`
		Owns        []string `json:"owns"`
	}
	hub.mustJSON("GET", "/api/slack/senders", nil, &slackRows)
	if len(slackRows) != 1 || slackRows[0].SlackUserID != "U0OWNER" || !slices.Equal(slackRows[0].Owns, []string{"terra"}) {
		t.Fatalf("Slack senders = %+v; want U0OWNER owning terra", slackRows)
	}

	hub.signedInAs("noa", "member")
	hub.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": "noa"}, nil)
	if owns := tgOwns(); len(owns[8181]) != 0 {
		t.Fatalf("8181 still owns %v once noa owns alpha", owns[8181])
	}
}
