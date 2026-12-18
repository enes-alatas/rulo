//go:build integration

package itest

import (
	"database/sql"
	"net/http"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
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
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(srv.dataDir)+"?_pragma=busy_timeout(5000)")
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
