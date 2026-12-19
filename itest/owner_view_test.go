//go:build integration

package itest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// A loop's view says whether its owner can be reached on the loop's
// surface and why not, and names an unclaimed owner by its public name,
// never by a chat account id alone (ADR-0075).
func TestALoopsViewSaysWhetherItsOwnerCanBeReached(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha", "beta")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})
	srv.createLoop("beta", map[string]any{"tg_bot_token": "beta"})

	legacy := user{ID: 8181, First: "Legacy", Username: "legacy"}
	srv.allowLegacySender(legacy, "alpha")
	view := srv.loop("alpha")
	if !view.OwnerReachable || view.OwnerUnreachableWhy != "" || view.OwnerUnclaimed == nil ||
		view.OwnerUnclaimed.Surface != "telegram" || view.OwnerUnclaimed.Name != "@legacy" {
		t.Fatalf("unclaimed alpha: reachable %v %q, unclaimed %+v; want reachable, @legacy on telegram",
			view.OwnerReachable, view.OwnerUnreachableWhy, view.OwnerUnclaimed)
	}
	if srv.reachedTG("alpha") != legacy.ID {
		t.Fatalf("alpha reaches Telegram %d; want the unclaimed @legacy, %d", srv.reachedTG("alpha"), legacy.ID)
	}
	srv.noChatAccountID("/api/loops", "/api/loops/alpha")

	// an account with no handle is named by the name it shows
	handleless := user{ID: 8182, First: "Handleless"}
	srv.allowLegacySender(handleless, "beta")
	if view := srv.loop("beta"); view.OwnerUnclaimed == nil || view.OwnerUnclaimed.Name != "Handleless" {
		t.Fatalf("beta's unclaimed owner = %+v, want named Handleless", view.OwnerUnclaimed)
	}

	noa := srv.signedInAs("noa", "member")
	friend := user{ID: 8183, First: "Friend", Username: "friend"}
	srv.confirmLink(tg, "beta", friend, noa, "noa")
	view = loopView{} // a decode leaves a field the answer omits as it was
	srv.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": "noa"}, &view)
	if !view.OwnerReachable || view.OwnerUnreachableWhy != "" || view.OwnerUnclaimed != nil {
		t.Fatalf("alpha owned by linked noa: reachable %v %q, unclaimed %+v; want reachable, none unclaimed",
			view.OwnerReachable, view.OwnerUnreachableWhy, view.OwnerUnclaimed)
	}

	if resp, body := srv.asCookie("DELETE", "/api/me/links/telegram", noa, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove noa's link = %d %s", resp.StatusCode, body)
	}
	view = srv.loop("alpha")
	if view.OwnerReachable || view.OwnerUnreachableWhy != "no_link" || view.OwnerUser != "noa" {
		t.Fatalf("alpha once noa's link went: reachable %v %q, user %q; want noa, unreachable for no_link",
			view.OwnerReachable, view.OwnerUnreachableWhy, view.OwnerUser)
	}

	// blocking an unclaimed owner ends the claim, leaving no owner
	srv.mustJSON("POST", "/api/telegram/senders/8182/block", nil, nil)
	view = srv.loop("beta")
	if view.OwnerReachable || view.OwnerUnreachableWhy != "no_owner" || view.OwnerUnclaimed != nil || view.OwnerUser != "" {
		t.Fatalf("beta once its unclaimed owner was blocked: reachable %v %q, unclaimed %+v, user %q; want no_owner",
			view.OwnerReachable, view.OwnerUnreachableWhy, view.OwnerUnclaimed, view.OwnerUser)
	}

	// a Slack account left on a Telegram loop's row, as a detached Slack
	// app leaves one, is off the loop's surface and owns nothing
	raw, err := openHubDB(srv.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`UPDATE loops SET owner_slack_user_id='U0SYNTH01' WHERE name='beta'`); err != nil {
		t.Fatal(err)
	}
	view = srv.loop("beta")
	if view.OwnerReachable || view.OwnerUnreachableWhy != "no_owner" || view.OwnerUnclaimed != nil {
		t.Fatalf("beta holding a leftover Slack account: reachable %v %q, unclaimed %+v; want no_owner, none unclaimed",
			view.OwnerReachable, view.OwnerUnreachableWhy, view.OwnerUnclaimed)
	}
}

// noChatAccountID fails the test if a GET of any path carries a chat
// account id in its answer: the loop's view names the owner user and their
// reach, never the account owner_dm reaches (#1941).
func (hub *server) noChatAccountID(paths ...string) {
	hub.t.Helper()
	for _, path := range paths {
		resp, body := hub.do("GET", path, nil)
		if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "owner_tg_user_id") ||
			strings.Contains(string(body), "owner_slack_user_id") {
			hub.t.Fatalf("GET %s = %d, carrying a chat account id:\n%s", path, resp.StatusCode, body)
		}
	}
}

// reachedTG is the Telegram account owner_dm reaches for the loop named, 0
// for none, as the store resolves it at the read. The loop's view carries
// no chat account id (#1941), so a test of whom the owner resolves to asks
// the store.
func (hub *server) reachedTG(name string) int64 { return hub.storedLoop(name).OwnerTGUserID }

// reachedSlack is reachedTG's Slack account, "" for none.
func (hub *server) reachedSlack(name string) string { return hub.storedLoop(name).OwnerSlackUserID }

// storedLoop reads the loop named from the store, as the hub resolves it.
func (hub *server) storedLoop(name string) *store.Loop {
	hub.t.Helper()
	db := openStoreAt(hub.t, hub.dataDir)
	defer db.Close()
	loopRecord, err := db.Loops().GetByName(context.Background(), name)
	if err != nil {
		hub.t.Fatalf("read %s from the store: %v", name, err)
	}
	return loopRecord
}

// A Slack loop whose row still holds a Telegram account, as a loop that
// moved from Telegram to Slack keeps one, names no owner by it: owner_dm
// reaches nobody on Telegram from a Slack loop, so the view's
// owner_username stays empty rather than naming that account (#1941).
func TestASlackLoopNamesNoOwnerByATelegramAccount(t *testing.T) {
	t.Parallel()
	slack := startFakeSlack(t)
	slack.addApp(slackBotToken, slackAppToken, terraBot)
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--slack-api-base", slack.srv.URL)
	hub.createLoop("terra", slackPair(slackAppToken, slackBotToken))
	legacy := user{ID: 8191, First: "Legacy", Username: "legacy"}
	hub.allowLegacySender(legacy)
	raw, err := openHubDB(hub.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`UPDATE loops SET owner_user_id=NULL, owner_slack_user_id='', owner_tg_user_id=? WHERE name='terra'`,
		legacy.ID); err != nil {
		t.Fatal(err)
	}
	if hub.reachedTG("terra") != legacy.ID {
		t.Fatal("terra's row holds no Telegram account to leave unnamed")
	}
	if view := hub.loop("terra"); view.OwnerUsername != "" || view.OwnerReachable {
		t.Fatalf("terra on Slack: owner_username %q, reachable %v; want no owner named by a Telegram account, none reachable",
			view.OwnerUsername, view.OwnerReachable)
	}
}
