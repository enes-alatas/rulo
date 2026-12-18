//go:build integration

package itest

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// allowLegacySender makes person an allowed sender no user is linked as,
// as a hub from before ADR-0051 holds them: a pending row, which nothing
// creates any more, then allowed through the senders route. Each loop
// named is theirs as an unclaimed owner, as migration 0095 leaves a loop
// whose owning account is linked to no user (ADR-0075); nothing else
// writes one any more.
func (s *server) allowLegacySender(person user, loops ...string) {
	s.t.Helper()
	db, err := sqlite.Open(datadir.DBPath(s.dataDir))
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	if err := db.TGSenders().Create(context.Background(), &store.TGSender{TGUserID: person.ID,
		Username: person.Username, Display: person.First, Status: store.SenderPending,
		FirstSeenVia: "dm:alpha"}); err != nil {
		s.t.Fatalf("legacy sender: %v", err)
	}
	if len(loops) > 0 {
		raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(s.dataDir)+"?_pragma=busy_timeout(5000)")
		if err != nil {
			s.t.Fatal(err)
		}
		defer raw.Close()
		for _, name := range loops {
			if _, err := raw.Exec(`UPDATE loops SET owner_user_id=NULL, owner_tg_user_id=?, owner_dm_chat_id=0 WHERE name=?`,
				person.ID, name); err != nil {
				s.t.Fatalf("legacy owner of %s: %v", name, err)
			}
		}
	}
	s.mustJSON("POST", "/api/telegram/senders/"+strconv.FormatInt(person.ID, 10)+"/allow", nil, nil)
}

// senderUsers is the user each Telegram sender is linked to, "" for one
// not linked, by sender id.
func (s *server) senderUsers() map[int64]string {
	s.t.Helper()
	var senders []struct {
		TGUserID int64  `json:"tg_user_id"`
		User     string `json:"user"`
	}
	s.mustJSON("GET", "/api/telegram/senders", nil, &senders)
	out := map[int64]string{}
	for _, sender := range senders {
		out[sender.TGUserID] = sender.User
	}
	return out
}

// A loop's owner is named as a hub user, and is the person their link on
// the loop's surface is (#731). A user with no link there owns it too,
// unreachable until they link one, and naming them ends an unclaimed
// owner's claim.
// An allowed sender from before ADR-0051, whom no user is linked as, keeps
// owning and reaching their loop as an unclaimed owner, shown as not
// linked, and removing the owner's link leaves the loop theirs, unreachable
// on Telegram until they link again (ADR-0075).
func TestALoopsOwnerIsAUserByTheirLink(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha", "beta")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})
	srv.createLoop("beta", map[string]any{"tg_bot_token": "beta"})

	legacy := user{ID: 6767, First: "Legacy", Username: "legacy"}
	srv.allowLegacySender(legacy, "alpha", "beta")
	if v := srv.loop("alpha"); v.OwnerTGUserID != legacy.ID || v.OwnerUser != "" {
		t.Fatalf("alpha's owner = %d, user %q; want %d, not linked", v.OwnerTGUserID, v.OwnerUser, legacy.ID)
	}
	if got, ok := srv.senderUsers()[legacy.ID]; !ok || got != "" {
		t.Fatalf("legacy sender listed %v as user %q; want listed, not linked", ok, got)
	}
	tg.dm("alpha", legacy, "an unlinked owner still reaches alpha")
	srv.waitForMessage("an unlinked owner still reaches alpha")

	noa := srv.signedInAs("noa", "member")
	// a user with no link on the loop's surface owns it all the same, and
	// naming them ends the unclaimed owner's claim (ADR-0075)
	var unlinked loopView
	srv.mustJSON("PUT", "/api/loops/beta/owner", map[string]any{"user": "noa"}, &unlinked)
	if unlinked.OwnerUser != "noa" || unlinked.OwnerTGUserID != 0 || unlinked.OwnerUnclaimed != nil ||
		unlinked.OwnerUnreachableWhy != "no_link" {
		t.Fatalf("beta owned by unlinked noa: user %q, reaching %d, unclaimed %+v, why %q; want noa, unreachable for no_link",
			unlinked.OwnerUser, unlinked.OwnerTGUserID, unlinked.OwnerUnclaimed, unlinked.OwnerUnreachableWhy)
	}
	var changes []struct {
		Action string `json:"action"`
	}
	srv.mustJSON("GET", "/api/changes?loop=beta", nil, &changes)
	if len(changes) == 0 || changes[0].Action != "owner" {
		t.Fatalf("beta's change record = %+v, want the owner change newest", changes)
	}
	resp, body := srv.do("PUT", "/api/loops/alpha/owner", map[string]any{"user": "nobody"})
	var answer struct {
		Code string `json:"code"`
	}
	if resp.StatusCode != http.StatusBadRequest || json.Unmarshal(body, &answer) != nil || answer.Code != "unknown_user" {
		t.Fatalf("owner nobody = %d %s; want 400 unknown_user", resp.StatusCode, body)
	}

	friend := user{ID: 6768, First: "Friend", Username: "friend"}
	srv.confirmLink(tg, "beta", friend, noa, "noa")
	var v loopView
	srv.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": "noa"}, &v)
	if v.OwnerTGUserID != friend.ID || v.OwnerUser != "noa" || v.OwnerDMReady {
		t.Fatalf("alpha owned by noa: owner %d, user %q, ready %v; want %d, noa, not ready",
			v.OwnerTGUserID, v.OwnerUser, v.OwnerDMReady, friend.ID)
	}
	if got := srv.senderUsers()[friend.ID]; got != "noa" {
		t.Fatalf("friend listed as user %q, want noa", got)
	}
	tg.dm("alpha", friend, "hi from your owner")
	waitOwnerDMReady(t, srv, "alpha")

	if resp, body := srv.asCookie("DELETE", "/api/me/links/telegram", noa, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove noa's link = %d %s", resp.StatusCode, body)
	}
	if v := srv.loop("alpha"); v.OwnerTGUserID != 0 || v.OwnerUser != "noa" || v.OwnerDMReady {
		t.Fatalf("after noa's link went: owner %d, user %q, ready %v; want noa, unreachable", v.OwnerTGUserID, v.OwnerUser, v.OwnerDMReady)
	}

	// only removing the user leaves their loops with no owner
	if resp, body := srv.do("DELETE", "/api/users/noa", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove noa = %d %s", resp.StatusCode, body)
	}
	for _, name := range []string{"alpha", "beta"} {
		if after := srv.loop(name); after.OwnerUser != "" || after.OwnerUnreachableWhy != "no_owner" {
			t.Fatalf("%s once noa was removed: user %q, why %q; want no_owner", name, after.OwnerUser, after.OwnerUnreachableWhy)
		}
	}
}

// A Slack loop's owner is named as a user too, by their Slack link (#731).
func TestASlackLoopsOwnerIsAUserByTheirLink(t *testing.T) {
	t.Parallel()
	srv, _ := startSlackFleet(t)
	name := "slack-" + strings.ToLower(slackOperator)
	var owned struct {
		OwnerSlackUserID string `json:"owner_slack_user_id"`
		OwnerUser        string `json:"owner_user"`
	}
	srv.mustJSON("PUT", "/api/loops/terra/owner", map[string]any{"user": name}, &owned)
	if owned.OwnerSlackUserID != slackOperator || owned.OwnerUser != name {
		t.Fatalf("terra owned by %s reads %+v; want %s", name, owned, slackOperator)
	}
	var senders []struct {
		SlackUserID string `json:"slack_user_id"`
		User        string `json:"user"`
	}
	srv.mustJSON("GET", "/api/slack/senders", nil, &senders)
	if len(senders) != 1 || senders[0].SlackUserID != slackOperator || senders[0].User != name {
		t.Fatalf("slack senders = %+v; want %s linked to %s", senders, slackOperator, name)
	}
}
