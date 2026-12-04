//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"
)

// The identity catalog is resolved per wake (#45): what a loop is told it
// can address must match what the fleet currently is — a peer added, an
// owner configured, a private chat finally captured — without a restart.

func TestCatalogFollowsTheFleet(t *testing.T) {
	t.Parallel()
	s := startServer(t, t.TempDir())
	ws := workspaceWithScript(t, "!sysprompt\n")
	// made in no team, aster starts in no channel (ADR-0068); the operator
	// puts it in one later
	s.createLoop("aster", map[string]any{"workspace_path": ws, "workspace_mode": "dir", "fleet": false})

	at := time.Now().UnixMilli()
	s.message("aster", "who is there")
	first := waitPrompt(t, s, "aster", at)
	for _, want := range []string{
		"WHO YOU CAN ADDRESS",
		"You are @aster",
		"You are in no channel: no other loop can reach you",
		"You have no surface attached, so there is no owner_dm",
	} {
		if !strings.Contains(first.ResultText, want) {
			t.Fatalf("a new loop's catalog lacks %q:\n%s", want, first.ResultText)
		}
	}

	// A peer added while the loop sleeps does not reach its system prompt on
	// the next wake: that wake resumes a session whose prompt was fixed when
	// it was created (#162). The loop is told in the turn instead — pinned
	// by TestStandingInstructionsReachARunningSession — and the prompt
	// itself catches up at the loop's next rotation.
	s.waitState("aster", "asleep", 30*time.Second)
	s.createLoop("briar", map[string]any{"mission": "review what aster writes"})
	s.joinChannel(fleetChannel, "aster")
	at = time.Now().UnixMilli()

	s.message("aster", "and now")
	second := waitPrompt(t, s, "aster", at)
	if second.SessionID != first.SessionID {
		t.Fatalf("the loop was expected to resume its session, not rotate yet: %s -> %s", first.SessionID, second.SessionID)
	}
	if strings.Contains(second.ResultText, "@briar") {
		t.Fatalf("a resumed session was expected to still run the catalog it was created with:\n%s", second.ResultText)
	}

	third := waitPromptAfterRotation(t, s, "aster", first.SessionID)
	if !strings.Contains(third, "@briar — review what aster writes") {
		t.Fatalf("a peer added since the last wake never reached the prompt:\n%s", third)
	}
}

// With telegram configured, the catalog names the loop's own bot, its
// owner, and whether it can reach them privately yet — the part a loop
// cannot discover for itself, since owner_dm simply fails until the owner
// has written.
func TestCatalogNamesTheOwnerAndDMReadiness(t *testing.T) {
	t.Parallel()
	operator := user{ID: 7171, First: "Operator", Username: "operator"}
	ws := workspaceWithScript(t, "!sysprompt\n")
	srv, tg := startTelegramFleet(t, operator, map[string]any{"workspace_path": ws})

	// The loops are created before the group is bound and the owner known,
	// so the session the creation tick minted holds a catalog from before
	// any of it (#162). Rotating gives the loop a session whose prompt was
	// rendered against the fleet as it now is.
	at := time.Now().UnixMilli()
	srv.message("alpha", "who is there")
	minted := waitPrompt(t, srv, "alpha", at)
	before := waitPromptAfterRotation(t, srv, "alpha", minted.SessionID)
	for _, want := range []string{
		"posting in telegram as @alpha_bot",
		"    owner_dm      your owner's private Telegram chat",
		"    channel:<name>\n                  one of your channels",
		"Your owner is @operator, but there is no private chat with",
		"@beta —",
		"The people who can talk to this fleet",
		"@mentioning a person in a channel is public",
		"Only owner_dm and dm:<name> are kept from the hub's members; every user\n  of this hub reads control_room.",
		"- Keep what your owner tells you in owner_dm, and what anyone tells you in",
		"    dm:<name>     a private Telegram chat with anyone else allowed",
		"messaged you\n  privately: nobody yet.",
	} {
		if !strings.Contains(before, want) {
			t.Fatalf("catalog lacks %q before the owner writes:\n%s", want, before)
		}
	}

	srv.waitState("alpha", "asleep", 30*time.Second)
	tg.dm("alpha", operator, "here I am")
	waitOwnerDMReady(t, srv, "alpha")

	at = time.Now().UnixMilli()
	srv.message("alpha", "and now")
	onCapture := waitPrompt(t, srv, "alpha", at)
	after := waitPromptAfterRotation(t, srv, "alpha", onCapture.SessionID)
	if !strings.Contains(after, "Your owner is @operator; owner_dm reaches them privately") {
		t.Fatalf("catalog still reports the owner as unreachable:\n%s", after)
	}
	if strings.Contains(after, "no private chat with") {
		t.Fatalf("the stale unreachable line survived the capture:\n%s", after)
	}

	// Someone else who messages the loop privately is someone it can write
	// to first from then on (ADR-0049).
	friend := user{ID: 7272, First: "Friend", Username: "friend"}
	srv.allowSender(tg, "beta", friend)
	srv.waitState("alpha", "asleep", 30*time.Second)
	tg.dm("alpha", friend, "hello alpha")
	srv.waitForMessage("hello alpha")
	srv.waitState("alpha", "asleep", 30*time.Second)

	at = time.Now().UnixMilli()
	srv.message("alpha", "and after the friend")
	onFriend := waitPrompt(t, srv, "alpha", at)
	withFriend := waitPromptAfterRotation(t, srv, "alpha", onFriend.SessionID)
	if !strings.Contains(withFriend, "messaged you\n  privately: dm:friend.") {
		t.Fatalf("catalog does not list the friend as someone to write to first:\n%s", withFriend)
	}
}

// The addressing half of the prompt is rendered from the conversations the
// loop has (#288): a loop is taught owner_dm only with a surface attached and
// channel:<name> only while it is in a channel, and the hub refuses the
// others with a hint that lists the same destinations.
func TestPromptDescribesTheLoopsConversations(t *testing.T) {
	t.Parallel()
	t.Run("no surface, in no channel", func(t *testing.T) {
		s := startServer(t, t.TempDir())
		ws := workspaceWithScript(t, "!sysprompt\n")
		s.createLoop("aster", map[string]any{"workspace_path": ws, "workspace_mode": "dir", "fleet": false})
		s.createLoop("briar", nil)

		at := time.Now().UnixMilli()
		s.message("aster", "who is there")
		prompt := waitPrompt(t, s, "aster", at).ResultText
		for _, want := range []string{
			"    control_room  your thread in the Rulo web UI, which every user of",
			"You are in no channel, so nothing you send fans out",
			"You have no surface attached, so there is no owner_dm",
			"You are in no channel: no other loop can reach you",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, notWant := range []string{"    owner_dm ", "    dm:<name> ", "    group ", "@briar", "Telegram"} {
			if strings.Contains(prompt, notWant) {
				t.Errorf("prompt teaches %q, which this loop does not have:\n%s", notWant, prompt)
			}
		}

		sess := mcpSession(t, s, hubMCPToken(t, s, "aster"))
		for _, dest := range []string{"owner_dm", "dm:briar", "group"} {
			res := callSend(t, sess, map[string]any{"destination": dest, "text": "@briar hello"})
			wantSendError(t, res, "no_such_destination")
			if text := resultText(res); !strings.HasSuffix(strings.TrimSpace(text), "you can send to control_room") {
				t.Errorf("the %s refusal does not name the one destination aster has: %s", dest, text)
			}
		}
	})

	t.Run("Telegram, in no channel", func(t *testing.T) {
		operator := user{ID: 7272, First: "Operator", Username: "operator"}
		ws := workspaceWithScript(t, "!sysprompt\n")
		srv, _ := startTelegramFleet(t, operator, map[string]any{"workspace_path": ws, "fleet": false})

		at := time.Now().UnixMilli()
		srv.message("alpha", "who is there")
		prompt := waitPrompt(t, srv, "alpha", at).ResultText
		for _, want := range []string{
			"    owner_dm      your owner's private Telegram chat",
			"posting in telegram as @alpha_bot",
			"You are in no channel: no other loop can reach you",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, notWant := range []string{"    group ", "@beta", "The people who can talk to this fleet"} {
			if strings.Contains(prompt, notWant) {
				t.Errorf("prompt teaches %q, which this loop does not have:\n%s", notWant, prompt)
			}
		}

		sess := mcpSession(t, srv, hubMCPToken(t, srv, "alpha"))
		res := callSend(t, sess, map[string]any{"destination": "channel:fleet", "text": "@beta hello"})
		wantSendError(t, res, "no_such_destination")
		if text := resultText(res); !strings.Contains(text, "you can send to owner_dm, dm:<name>, control_room") {
			t.Errorf("the group refusal does not name alpha's destinations: %s", text)
		}
	})
}

// waitPromptAfterRotation returns the system prompt of the session a loop
// lands on after its current one is rotated on demand (#93). A resumed
// session keeps the prompt it was created with (#162), and nothing rotates a
// loop to chase a prompt change, so this is how a change reaches the system
// prompt rather than only the transcript: the operator asks, and the fresh
// session is spawned with the prompt rendered at that wake.
func waitPromptAfterRotation(t *testing.T, s *server, name, old string) string {
	t.Helper()
	s.mustJSON("POST", "/api/loops/"+name+"/rotate", nil, nil)
	// /rotate answers 202 before the rotation lands: a loop still draining
	// takes it at its next quiet boundary, and a message sent before then is
	// queued work that runs first, on the old session (#880). So the wake is
	// sent once the old session is retired.
	deadline := time.Now().Add(30 * time.Second)
	for s.loop(name).CurrentSessionID == old {
		if time.Now().After(deadline) {
			t.Fatalf("%s still on session %s 30s after /rotate", name, old)
		}
		time.Sleep(50 * time.Millisecond)
	}
	at := time.Now().UnixMilli()
	s.message(name, "wake on the successor")
	tn := s.waitTurn(name, 30*time.Second, func(tn turn) bool {
		return tn.EndedAt >= at && tn.SessionID != old &&
			strings.Contains(tn.ResultText, "WHO YOU CAN ADDRESS")
	})
	return tn.ResultText
}

// waitPrompt returns the !sysprompt turn that replayed a loop's system
// prompt, from a turn that ended at or after notBefore. The whole turn
// rather than its text: which session replayed the prompt is half of what a
// caller needs, since a resumed session replays the one it was created with
// (#162).
func waitPrompt(t *testing.T, s *server, name string, notBefore int64) turn {
	t.Helper()
	return s.waitTurn(name, 20*time.Second, func(tn turn) bool {
		return tn.EndedAt >= notBefore && strings.Contains(tn.ResultText, "WHO YOU CAN ADDRESS")
	})
}
