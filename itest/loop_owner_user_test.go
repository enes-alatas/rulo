//go:build integration

package itest

import (
	"strings"
	"testing"
)

// unclaimedLog is the start log's words while a loop holds an unclaimed
// owner (ADR-0075).
const unclaimedLog = "belongs to no user"

// An account that owned a loop before ADR-0075, linked to no user, stays
// its unclaimed owner: owner_dm keeps reaching that person, and the hub
// says at each start how many loops hold one. When the person links the
// account, their user owns the loop, owner_dm still reaches them in the
// same chat, and the start log falls silent.
func TestAnUnclaimedOwnerKeepsReachingAndPassesToTheirLink(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha")
	dataDir := t.TempDir()
	srv := startTelegramServer(t, dataDir, tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})

	legacy := user{ID: 7171, First: "Legacy", Username: "legacy"}
	srv.allowLegacySender(legacy, "alpha")
	if view := srv.loop("alpha"); srv.reachedTG("alpha") != legacy.ID || view.OwnerUser != "" {
		t.Fatalf("alpha's owner = %d, user %q; want %d unclaimed", srv.reachedTG("alpha"), view.OwnerUser, legacy.ID)
	}
	tg.dm("alpha", legacy, "hello alpha")
	waitOwnerDMReady(t, srv, "alpha")
	alpha := mcpSession(t, srv, hubMCPToken(t, srv, "alpha"))
	if res := callSend(t, alpha, map[string]any{"destination": "owner_dm", "text": "to the unclaimed owner"}); res.IsError {
		t.Fatalf("owner_dm to an unclaimed owner: %s", resultText(res))
	}
	tg.waitSent(t, legacy.ID, "to the unclaimed owner")

	srv.stop()
	srv = startTelegramServer(t, dataDir, tg)
	if !srv.logged(unclaimedLog) {
		t.Fatal("a start with an unclaimed owner didn't say so")
	}

	noa := srv.signedInAs("noa", "member")
	srv.confirmLink(tg, "alpha", legacy, noa, "noa")
	view := srv.loop("alpha")
	if view.OwnerUser != "noa" || srv.reachedTG("alpha") != legacy.ID || !view.OwnerDMReady {
		t.Fatalf("once legacy linked: user %q, owner %d, ready %v; want noa reaching %d in the same chat",
			view.OwnerUser, srv.reachedTG("alpha"), view.OwnerDMReady, legacy.ID)
	}
	alpha = mcpSession(t, srv, hubMCPToken(t, srv, "alpha"))
	if res := callSend(t, alpha, map[string]any{"destination": "owner_dm", "text": "to the claimed owner"}); res.IsError {
		t.Fatalf("owner_dm once claimed: %s", resultText(res))
	}
	tg.waitSent(t, legacy.ID, "to the claimed owner")

	srv.stop()
	srv = startTelegramServer(t, dataDir, tg)
	if strings.Contains(srv.log(), unclaimedLog) {
		t.Fatal("the start log still counts an unclaimed owner after the claim passed to a user")
	}
}

// An unclaimed owner's claim ends when their sender is blocked or deleted:
// the account has no user to come back through, so the loop has no owner
// and its owner_dm says so (ADR-0075).
func TestAnUnclaimedOwnersClaimEndsWithTheirSender(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})

	blocked := user{ID: 7272, First: "Blocked", Username: "blocked"}
	srv.allowLegacySender(blocked, "alpha")
	srv.mustJSON("POST", "/api/telegram/senders/7272/block", nil, nil)
	if view := srv.loop("alpha"); srv.reachedTG("alpha") != 0 || view.OwnerUser != "" {
		t.Fatalf("after blocking the unclaimed owner: owner %d, user %q; want none", srv.reachedTG("alpha"), view.OwnerUser)
	}
	alpha := mcpSession(t, srv, hubMCPToken(t, srv, "alpha"))
	if res := callSend(t, alpha, map[string]any{"destination": "owner_dm", "text": "anyone?"}); !res.IsError ||
		!strings.Contains(resultText(res), "owner_not_configured") {
		t.Fatalf("owner_dm with the claim ended: %s", resultText(res))
	}

	deleted := user{ID: 7373, First: "Deleted", Username: "deleted"}
	srv.allowLegacySender(deleted, "alpha")
	if got := srv.reachedTG("alpha"); got != deleted.ID {
		t.Fatalf("alpha's owner = %d, want the next unclaimed owner %d", got, deleted.ID)
	}
	if resp, body := srv.do("DELETE", "/api/telegram/senders/7373", nil); resp.StatusCode != 200 {
		t.Fatalf("deleting the sender = %d %s", resp.StatusCode, body)
	}
	if view := srv.loop("alpha"); srv.reachedTG("alpha") != 0 || view.OwnerUser != "" {
		t.Fatalf("after deleting the unclaimed owner: owner %d, user %q; want none", srv.reachedTG("alpha"), view.OwnerUser)
	}
}

// When the owner relinks their Telegram account, owner_dm follows them to
// the new one, never through the chat the old account wrote from: it
// waits for the new account's first message to the bot, then reaches it
// (ADR-0075).
func TestARelinkMovesOwnerDMToTheNewAccount(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})

	noa := srv.signedInAs("noa", "member")
	before := user{ID: 7474, First: "Before", Username: "before"}
	srv.confirmLink(tg, "alpha", before, noa, "noa")
	srv.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": "noa"}, nil)
	tg.dm("alpha", before, "hi from the first account")
	waitOwnerDMReady(t, srv, "alpha")

	after := user{ID: 7575, First: "After", Username: "after"}
	srv.confirmLink(tg, "alpha", after, noa, "noa")
	view := srv.loop("alpha")
	if view.OwnerUser != "noa" || srv.reachedTG("alpha") != after.ID || view.OwnerDMReady {
		t.Fatalf("after the relink: user %q, owner %d, ready %v; want noa reaching %d, no chat yet",
			view.OwnerUser, srv.reachedTG("alpha"), view.OwnerDMReady, after.ID)
	}
	alpha := mcpSession(t, srv, hubMCPToken(t, srv, "alpha"))
	if res := callSend(t, alpha, map[string]any{"destination": "owner_dm", "text": "too early"}); !res.IsError ||
		!strings.Contains(resultText(res), "owner_dm_unavailable") {
		t.Fatalf("owner_dm before the new account wrote: %s", resultText(res))
	}

	tg.dm("alpha", after, "hi from the new account")
	waitOwnerDMReady(t, srv, "alpha")
	if res := callSend(t, alpha, map[string]any{"destination": "owner_dm", "text": "to the new account"}); res.IsError {
		t.Fatalf("owner_dm once the new account wrote: %s", resultText(res))
	}
	tg.waitSent(t, after.ID, "to the new account")
	for _, sent := range tg.sentTo(before.ID) {
		if strings.Contains(sent.Text, "too early") || strings.Contains(sent.Text, "to the new account") {
			t.Fatalf("owner_dm still reached the old account: %q", sent.Text)
		}
	}
}
