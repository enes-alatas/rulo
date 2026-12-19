//go:build integration

package itest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A loop's owner is configured, not inferred (#73): only that person's DMs
// reach the loop, and owner_dm always addresses them — which is what lets a
// loop open a private conversation on a tick rather than only in reply.

// A loop the operator token creates is owned by admin, the hub's earliest
// owner, reached through the operator's Telegram link to admin, and a
// proactive owner_dm on a turn with no inbound DM reaches their chat.
func TestProactiveOwnerDMWithoutAnInboundDM(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6161, First: "Operator", Username: "operator"}
	// line 1 answers the creation tick; line 2 answers a control_room
	// message — a turn that is not a DM at all
	ws := workspaceWithScript(t, "!ctx 0\n"+
		`!send {"destination":"owner_dm","text":"the deploy needs you"}`+"\n")
	srv, tg := startTelegramFleet(t, operator, map[string]any{"workspace_path": ws})

	if got := srv.reachedTG("alpha"); got != operator.ID {
		t.Fatalf("owner = %d, want the first allowlisted sender %d", got, operator.ID)
	}
	// The owner has only ever written in the group, so there is no private
	// chat yet: the send must say so rather than find some other audience.
	srv.message("alpha", "anything private?")
	srv.waitTurn("alpha", 20*time.Second, func(tn turn) bool {
		return strings.Contains(tn.ResultText, "owner_dm_unavailable")
	})
	for _, m := range tg.sentTo(groupChatID) {
		if strings.Contains(m.Text, "the deploy needs you") {
			t.Fatalf("an unroutable owner DM fell back to the group: %q", m.Text)
		}
	}

	// The owner writes to this loop's bot once; that captures the chat.
	tg.dm("alpha", operator, "hi alpha")
	waitOwnerDMReady(t, srv, "alpha")

	srv.message("alpha", "now try again")
	sent := tg.waitSent(t, operator.ID, "the deploy needs you")
	if sent.Token != "alpha" {
		t.Fatalf("owner DM sent by bot %q, want alpha's own", sent.Token)
	}
}

// Messaging a bot does not make you its owner: a second allowlisted sender's
// DM leaves the owner as it was, and reaches the loop as the sender's own
// conversation, never as owner_dm (ADR-0049).
func TestAnotherSenderCannotBecomeTheOwner(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6262, First: "Operator", Username: "operator"}
	srv, tg := startTelegramFleet(t, operator)
	stranger := user{ID: 6263, First: "Stranger", Username: "stranger"}

	srv.allowSender(tg, "alpha", stranger)
	tg.dm("alpha", stranger, "can you do this for me?")

	srv.waitForMessage("can you do this for me?")
	if got := srv.reachedTG("alpha"); got != operator.ID {
		t.Fatalf("owner = %d after a stranger's DM, want %d", got, operator.ID)
	}
	if got := srv.activityWith("can you do this for me?"); len(got) != 1 || got[0].Conversation != "dm:stranger" {
		t.Fatalf("a non-owner's DM was stored as %s", dump(got))
	}
}

// Losing access loses the reach, not the ownership (ADR-0075): blocking
// or deleting the owner's sender leaves the loop theirs, and its owner_dm
// is refused with the reason and the fix rather than quietly going on
// reaching them. Allowing them again brings the reach back.
func TestRevokingAccessEndsTheReachNotTheOwnership(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6565, First: "Operator", Username: "operator"}
	// line 1 answers the creation tick, line 2 the owner's DM, and only the
	// third — a turn taken after the owner is blocked — tries to send
	ws := workspaceWithScript(t, "!ctx 0\nnoted\n"+
		`!send {"destination":"owner_dm","text":"something private"}`+"\n")
	srv, tg := startTelegramFleet(t, operator, map[string]any{"workspace_path": ws})

	tg.dm("alpha", operator, "hi")
	waitOwnerDMReady(t, srv, "alpha")
	srv.waitTurn("alpha", 20*time.Second, func(tn turn) bool {
		return strings.Contains(tn.ResultText, "noted")
	})

	owner := srv.loop("alpha").OwnerUser
	if owner == "" {
		t.Fatal("alpha has no owner user to begin with")
	}
	srv.mustJSON("POST", "/api/telegram/senders/6565/block", nil, nil)
	v := srv.loop("alpha")
	if v.OwnerUser != owner || srv.reachedTG("alpha") != 0 || v.OwnerDMReady {
		t.Fatalf("after blocking the owner: user %q, owner %d, ready %v; want %s, unreachable", v.OwnerUser, srv.reachedTG("alpha"), v.OwnerDMReady, owner)
	}

	srv.message("alpha", "anything private?")
	srv.waitTurn("alpha", 20*time.Second, func(tn turn) bool {
		return strings.Contains(tn.ResultText, "owner_unreachable") && strings.Contains(tn.ResultText, "blocked")
	})
	for _, m := range tg.sentTo(operator.ID) {
		if strings.Contains(m.Text, "something private") {
			t.Fatalf("a loop still messaged its blocked owner: %q", m.Text)
		}
	}

	// allowed again, the owner is reached in the chat they wrote from
	srv.mustJSON("POST", "/api/telegram/senders/6565/allow", nil, nil)
	waitOwnerDMReady(t, srv, "alpha")

	// deleting the sender outright is the other exit from the allowlist
	resp, _ := srv.do("DELETE", "/api/telegram/senders/6565", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("deleting the sender = %d", resp.StatusCode)
	}
	if v := srv.loop("alpha"); v.OwnerUser != owner || srv.reachedTG("alpha") != 0 || v.OwnerDMReady {
		t.Fatalf("after deleting the owner's sender: user %q, owner %d, ready %v; want %s, unreachable", v.OwnerUser, srv.reachedTG("alpha"), v.OwnerDMReady, owner)
	}
}

// A person other than the owner holds a conversation of their own with
// each loop they write to (ADR-0049). A private chat's id is the human's
// user id in every bot's numbering, so the conversation is keyed to the
// loop as well: what they tell alpha is alpha's, and beta's is beta's.
func TestEachLoopHoldsItsOwnConversationWithAPerson(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6666, First: "Operator", Username: "operator"}
	srv, tg := startTelegramFleet(t, operator)
	stranger := user{ID: 6667, First: "Stranger", Username: "stranger"}

	srv.allowSender(tg, "alpha", stranger)

	tg.dm("alpha", stranger, "hello alpha")
	tg.dm("beta", stranger, "hello beta")
	srv.waitForMessage("hello alpha")
	srv.waitForMessage("hello beta")
	for loop, text := range map[string]string{"alpha": "hello alpha", "beta": "hello beta"} {
		messages := srv.activityWith(text)
		if len(messages) != 1 || messages[0].Conversation != "dm:stranger" || messages[0].ConversationLoopID != srv.loop(loop).ID {
			t.Fatalf("%q was not %s's conversation with the stranger: %+v", text, loop, messages)
		}
		srv.waitTurn(loop, 30*time.Second, func(tn turn) bool { return strings.Contains(tn.ResultText, text) })
	}
	for _, m := range tg.sentTo(stranger.ID) {
		if strings.Contains(m.Text, "direct messages only from") {
			t.Fatalf("a loop still turned the stranger away: %q", m.Text)
		}
	}
}

// The operator can reassign a loop's owner, and doing so drops the captured
// chat: it belonged to the previous owner's bot conversation.
func TestOwnerIsReassignableAndCaptureFollows(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6363, First: "Operator", Username: "operator"}
	srv, tg := startTelegramFleet(t, operator)
	colleague := user{ID: 6364, First: "Colleague", Username: "colleague"}

	tg.dm("alpha", operator, "hi")
	waitOwnerDMReady(t, srv, "alpha")

	srv.allowSender(tg, "beta", colleague)

	var v loopView
	srv.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": fmt.Sprintf("tg%d", colleague.ID)}, &v)
	if srv.reachedTG("alpha") != colleague.ID || v.OwnerDMReady {
		t.Fatalf("after reassignment: owner %d, ready %v; want %d and not ready",
			srv.reachedTG("alpha"), v.OwnerDMReady, colleague.ID)
	}
	tg.dm("alpha", colleague, "hi from your new owner")
	waitOwnerDMReady(t, srv, "alpha")

	// A sender named by id is refused: an owner is named as a user (#775).
	resp, _ := srv.do("PUT", "/api/loops/alpha/owner", map[string]any{"tg_user_id": colleague.ID})
	if resp.StatusCode != 400 {
		t.Fatalf("naming an allowed sender as owner by id = %d, want 400", resp.StatusCode)
	}
}

// The owner's address is stored, not rediscovered: it survives a restart of
// the orchestrator.
func TestOwnerDMSurvivesRestart(t *testing.T) {
	t.Parallel()
	operator := user{ID: 6464, First: "Operator", Username: "operator"}
	dir := t.TempDir()
	tg := startFakeTelegram(t, "alpha", "beta")
	srv := startTelegramServer(t, dir, tg)
	ws := workspaceWithScript(t, "!ctx 0\n"+
		`!send {"destination":"owner_dm","text":"still know where you are"}`+"\n")
	for _, name := range []string{"alpha", "beta"} {
		srv.createLoop(name, map[string]any{"tg_bot_token": name, "workspace_path": ws})
	}
	srv.allowOwner(tg, "alpha", operator)
	tg.dm("alpha", operator, "you own this one")
	waitOwnerDMReady(t, srv, "alpha")
	srv.stop()

	srv2 := startTelegramServer(t, dir, tg)
	if v := srv2.loop("alpha"); !v.OwnerDMReady || srv2.reachedTG("alpha") != operator.ID {
		t.Fatalf("after restart: owner %d, ready %v", srv2.reachedTG("alpha"), v.OwnerDMReady)
	}
	srv2.message("alpha", "say something private")
	if sent := tg.waitSent(t, operator.ID, "still know where you are"); sent.Token != "alpha" {
		t.Fatalf("owner DM sent by bot %q, want alpha's own", sent.Token)
	}
}

// waitOwnerDMReady blocks until the loop can write to its owner privately.
func waitOwnerDMReady(t *testing.T, s *server, name string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if s.loop(name).OwnerDMReady {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("loop %s never became ready to DM its owner", name)
}

// A link is self-service, so only an owner's makes them the fleet's owner:
// a member who links first owns no loop, old or new, and the owner who
// links after them takes every loop with none (ADR-0051).
func TestAMembersLinkOwnsNoLoop(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha", "beta")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})

	member := user{ID: 6565, First: "Member", Username: "member"}
	srv.allowSender(tg, "alpha", member)
	srv.createLoop("beta", map[string]any{"tg_bot_token": "beta"})
	for _, name := range []string{"alpha", "beta"} {
		if got := srv.reachedTG(name); got != 0 {
			t.Fatalf("%s's owner = %d after a member linked, want none", name, got)
		}
	}

	operator := user{ID: 6566, First: "Operator", Username: "operator"}
	srv.allowOwner(tg, "alpha", operator)
	for _, name := range []string{"alpha", "beta"} {
		if got := srv.reachedTG(name); got != operator.ID {
			t.Fatalf("%s's owner = %d after the owner linked, want %d", name, got, operator.ID)
		}
	}
}
