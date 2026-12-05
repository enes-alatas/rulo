package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// TestMessageConversationRoundTrip pins the conversation contract (ADR-0026):
// a message's conversation kind and loop key survive Insert → List unchanged,
// for both a per-loop kind and the group.
func TestMessageConversationRoundTrip(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	dm := &store.Message{
		TS: now, Origin: store.OriginTelegramDM, Author: "enes", Text: "hi",
		TGChatID: 42, TGMessageID: 7, TGBotLoopID: "l1",
		DeliveredTo:  []string{"l1"},
		Conversation: store.ConversationOwnerDM, ConversationLoopID: "l1",
	}
	group := &store.Message{
		TS: now + 1, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1",
		Text: "@milo done", Mentions: []string{"milo"}, DeliveredTo: []string{"l2"},
		Conversation: store.ConversationGroup, Channel: "fleet",
	}
	for _, message := range []*store.Message{dm, group} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
	}

	got, err := db.Messages().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2", len(got))
	}
	// List is newest-first: got[0] is the group message.
	if got[0].Conversation != store.ConversationGroup || got[0].ConversationLoopID != "" {
		t.Errorf("group message conversation = %q/%q, want %q/empty",
			got[0].Conversation, got[0].ConversationLoopID, store.ConversationGroup)
	}
	if got[1].Conversation != store.ConversationOwnerDM || got[1].ConversationLoopID != "l1" {
		t.Errorf("dm conversation = %q/%q, want %q/%q",
			got[1].Conversation, got[1].ConversationLoopID, store.ConversationOwnerDM, "l1")
	}
}

// TestListConversation pins the private-thread query: only the named kind
// and loop come back, newest first, with no bleed from the group or from
// another loop's thread.
func TestListConversation(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	for i, message := range []*store.Message{
		{TS: now, Origin: store.OriginWeb, Author: "operator", Text: "question",
			Conversation: store.ConversationControlRoom, ConversationLoopID: "l1"},
		{TS: now + 1, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1", Text: "answer",
			Conversation: store.ConversationControlRoom, ConversationLoopID: "l1"},
		{TS: now + 2, Origin: store.OriginWeb, Author: "operator", Text: "other loop's thread",
			Conversation: store.ConversationControlRoom, ConversationLoopID: "l2"},
		{TS: now + 3, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1", Text: "@milo group",
			Conversation: store.ConversationGroup, Channel: "fleet"},
	} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	got, err := db.Messages().ListConversation(ctx, store.ConversationControlRoom, "l1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "answer" || got[1].Text != "question" {
		t.Fatalf("ListConversation(control_room, l1) = %d messages (%+v), want the thread's 2 newest-first", len(got), got)
	}
}

// TestListChannel pins a channel's timeline: its own messages newest first,
// with no bleed from another channel or from a private thread (ADR-0038).
func TestListChannel(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	for i, message := range []*store.Message{
		{TS: now, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1", Text: "@milo fleet",
			Conversation: store.ConversationGroup, Channel: "fleet"},
		{TS: now + 1, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1", Text: "@milo backend",
			Conversation: store.ConversationGroup, Channel: "backend"},
		{TS: now + 2, Origin: store.OriginLoop, Author: "milo", FromLoopID: "l2", Text: "@terra backend again",
			Conversation: store.ConversationGroup, Channel: "backend"},
		{TS: now + 3, Origin: store.OriginWeb, Author: "operator", Text: "private",
			Conversation: store.ConversationControlRoom, ConversationLoopID: "l1"},
	} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	backend, err := db.Messages().ListChannel(ctx, "backend", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(backend) != 2 || backend[0].Text != "@terra backend again" || backend[1].Text != "@milo backend" {
		t.Fatalf("ListChannel(backend) = %+v, want its 2 newest-first", backend)
	}
	fleet, err := db.Messages().ListChannel(ctx, "fleet", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(fleet) != 1 || fleet[0].Text != "@milo fleet" {
		t.Fatalf("ListChannel(fleet) = %+v, want its one", fleet)
	}
}

// TestMessageReferencesAreOwnedPerBot pins what makes a reply target
// resolvable (#79): a surface id belongs to one bot, and the bot that only
// saw a message — never ingested it — still finds its own id for it.
func TestMessageReferencesAreOwnedPerBot(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	human := &store.Message{
		TS: now, Origin: store.OriginTelegramGroup, Author: "enes", Text: "ship it",
		TGChatID: -100, TGMessageID: 11, TGBotLoopID: "l1", TGKey: "k1",
		Conversation: store.ConversationGroup, Channel: "fleet",
	}
	reply := &store.Message{
		TS: now + 1, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1",
		Text: "on it", Conversation: store.ConversationGroup, Channel: "fleet",
	}
	for _, message := range []*store.Message{human, reply} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	// l1 ingested the human message under id 11; l2 saw the same message as
	// 512, its own numbering. l1 also posted a reply, which Telegram gave id 12.
	if err := db.Messages().RecordSighting(ctx, "k1", "l1", -100, 11, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().RecordSighting(ctx, "k1", "l2", -100, 512, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().PutRef(ctx, &store.SurfaceRef{
		MessageID: reply.ID, BotLoopID: "l1", TGChatID: -100, TGMessageID: 12}); err != nil {
		t.Fatal(err)
	}

	for _, testCase := range []struct {
		name   string
		bot    string
		msg    int64
		wantID int64
	}{
		{"ingesting bot's own sighting", "l1", human.ID, 11},
		{"another bot's sighting of the same message", "l2", human.ID, 512},
		{"the sender's own post", "l1", reply.ID, 12},
	} {
		ref, err := db.Messages().Ref(ctx, testCase.msg, testCase.bot)
		if err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		if ref.TGMessageID != testCase.wantID {
			t.Errorf("%s: got id %d, want %d", testCase.name, ref.TGMessageID, testCase.wantID)
		}
	}

	// A bot that never saw the post holds no id for it — the case that must
	// render as a quote instead of a native reply, never as a foreign id.
	if _, err := db.Messages().Ref(ctx, reply.ID, "l2"); err != store.ErrNotFound {
		t.Fatalf("a bot that never saw the post must hold no reference, got %v", err)
	}
	// Every bot's id for it is there to read, for the caller that knows
	// when another bot's id is usable (#607).
	if refs, err := db.Messages().Refs(ctx, reply.ID); err != nil || len(refs) != 1 ||
		*refs[0] != (store.SurfaceRef{MessageID: reply.ID, BotLoopID: "l1", TGChatID: -100, TGMessageID: 12}) {
		t.Fatalf("Refs(reply) = %+v, %v; want l1's 12", refs, err)
	}
	if refs, err := db.Messages().Refs(ctx, reply.ID+100); err != nil || len(refs) != 0 {
		t.Fatalf("Refs(unknown) = %+v, %v; want none", refs, err)
	}

	// The reverse direction: a surface id resolves back to the message, per bot.
	got, err := db.Messages().ByRef(ctx, "l2", -100, 512)
	if err != nil || got.ID != human.ID {
		t.Fatalf("ByRef via sighting = %v, %v; want message %d", got, err, human.ID)
	}
	if _, err := db.Messages().ByRef(ctx, "l1", -100, 512); err != store.ErrNotFound {
		t.Fatalf("another bot's id must not resolve, got %v", err)
	}
}

// TestTextTargetIsScopedToItsAuthor: the last-resort match for a reply
// target no bot holds an id for is scoped to the loop that posted it, so
// two loops saying the same words are no longer indistinguishable (#243).
// The property this protects is the one #79 protected by refusing to
// answer at all — never wake a loop about a message it did not write — and
// naming the author keeps it without losing the reply.
func TestTextTargetIsScopedToItsAuthor(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	insert := func(loopID, author, text string, ts int64) int64 {
		t.Helper()
		message := &store.Message{TS: ts, Origin: store.OriginLoop, Author: author,
			FromLoopID: loopID, Text: text, Conversation: store.ConversationGroup, Channel: "fleet"}
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
		return message.ID
	}

	aster := insert("l-aster", "aster", "on it", now)
	briar := insert("l-briar", "briar", "on it", now+1)

	// The words are the same; the author decides, and each resolves to its
	// own post rather than to the newer of the two.
	for loopID, want := range map[string]int64{"l-aster": aster, "l-briar": briar} {
		got, err := db.Messages().LatestGroupPostBy(ctx, loopID, "on it")
		if err != nil || got.ID != want {
			t.Fatalf("%s: got %v, %v; want message %d", loopID, got, err, want)
		}
	}

	// Said twice by one loop, the newest is the answer: whichever it is,
	// the loop woken is the one that wrote both.
	again := insert("l-aster", "aster", "on it", now+2)
	if got, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "on it"); err != nil || got.ID != again {
		t.Fatalf("repeat: got %v, %v; want message %d", got, err, again)
	}

	// A message too long to send whole goes out in parts, and a reply
	// quotes the part it was aimed at. The row holds all of it, so the
	// first part is a prefix of the stored text and resolves.
	long := insert("l-aster", "aster", "the plan\n\npart two", now+3)
	if got, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "the plan"); err != nil || got.ID != long {
		t.Fatalf("first part: got %v, %v; want message %d", got, err, long)
	}

	// A reply to a later part is not: it is neither the row's text nor a
	// prefix of it. Pinned as the known limit, so the shape is on record
	// rather than discovered by someone whose reply went nowhere.
	if _, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "part two"); err != store.ErrNotFound {
		t.Fatalf("a later part resolved = %v; the limit above it has changed", err)
	}

	// A later post that merely starts with the same words is a different
	// message, and does not win by being newer: the exact one is the one
	// that was quoted back.
	insert("l-aster", "aster", "on it, starting with the index", now+4)
	if got, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "on it"); err != nil || got.ID != again {
		t.Fatalf("longer and newer beat the exact match: got %v, %v; want message %d", got, err, again)
	}

	// A wildcard in the quoted text is a character to match, not a pattern:
	// "100%" is a prefix of the message that says 100% and of no other.
	pct := insert("l-aster", "aster", "100% of the budget", now+5)
	insert("l-aster", "aster", "100 of the budget", now+6)
	if got, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "100%"); err != nil || got.ID != pct {
		t.Fatalf("literal %%: got %v, %v; want message %d", got, err, pct)
	}

	if _, err := db.Messages().LatestGroupPostBy(ctx, "l-aster", "never said"); err != store.ErrNotFound {
		t.Fatalf("absent text = %v, want ErrNotFound", err)
	}
	if _, err := db.Messages().LatestGroupPostBy(ctx, "", "on it"); err != store.ErrNotFound {
		t.Fatalf("no author = %v, want ErrNotFound", err)
	}
}

// TestSendFailuresToTell pins the bookkeeping behind telling a loop its own
// words never arrived (#154, #561): only the sender's own failures, oldest
// first, told and then reminded of while unresolved, SendFailureTellings
// times in all, after which the loop has left them to the operator.
func TestSendFailuresToTell(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	mine := []*store.Message{
		{TS: now, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1",
			Text: "first", Conversation: store.ConversationGroup, Channel: "fleet"},
		{TS: now + 1, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1",
			Text: "second", Conversation: store.ConversationOwnerDM, ConversationLoopID: "l1"},
	}
	theirs := &store.Message{TS: now + 2, Origin: store.OriginLoop, Author: "iris",
		FromLoopID: "l2", Text: "theirs", Conversation: store.ConversationGroup, Channel: "fleet"}
	inbound := &store.Message{TS: now + 3, Origin: store.OriginTelegramDM, Author: "enes",
		Text: "inbound", Conversation: store.ConversationOwnerDM, ConversationLoopID: "l1"}
	delivered := &store.Message{TS: now + 4, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "got there", Conversation: store.ConversationGroup, Channel: "fleet"}
	for _, message := range append(mine, theirs, inbound, delivered) {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	for _, message := range append(mine, theirs) {
		if err := db.Messages().SetSendResult(ctx, message.ID, now, "chat not found"); err != nil {
			t.Fatal(err)
		}
	}

	lost, err := db.Messages().SendFailuresToTell(ctx, "l1")
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 2 {
		t.Fatalf("got %d failures to tell, want 2 (mine only)", len(lost))
	}
	if lost[0].Text != "first" || lost[1].Text != "second" {
		t.Errorf("failures out of order: %q then %q", lost[0].Text, lost[1].Text)
	}
	if lost[0].SendError != "chat not found" {
		t.Errorf("send error = %q, want the surface's reason", lost[0].SendError)
	}

	// Told, and still unresolved: each comes back as a reminder until it
	// has been told SendFailureTellings times, counting each telling.
	for telling := 1; telling <= store.SendFailureTellings; telling++ {
		if err := db.Messages().MarkSendFailuresTold(ctx, []int64{lost[0].ID, lost[1].ID}, now); err != nil {
			t.Fatal(err)
		}
		again, err := db.Messages().SendFailuresToTell(ctx, "l1")
		if err != nil {
			t.Fatal(err)
		}
		if telling < store.SendFailureTellings {
			if len(again) != 2 || again[0].SendFailureTellings != telling {
				t.Fatalf("after telling %d: %d rows to tell, want both as reminders counting %d", telling, len(again), telling)
			}
			if again[0].SendLeftByLoop {
				t.Fatalf("after telling %d: a failure still being reminded of reads as left", telling)
			}
			continue
		}
		if len(again) != 0 {
			t.Errorf("reminded past the last reminder: %d rows", len(again))
		}
	}
	// Left by the loop, and so still the operator's: unresolved, on their
	// list, and marked as one the loop chose not to deal with.
	left, err := db.Messages().Get(ctx, lost[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !left.SendLeftByLoop || left.SendResolvedAt != 0 {
		t.Errorf("a failure past its reminders: left %v, resolved at %d; want left and unresolved",
			left.SendLeftByLoop, left.SendResolvedAt)
	}
	if undelivered, err := db.Messages().Undelivered(ctx, "l1"); err != nil {
		t.Fatal(err)
	} else if len(undelivered) != 2 {
		t.Errorf("the operator's list holds %d after the loop left them, want 2", len(undelivered))
	}
	if _, err := db.Messages().ResolveSend(ctx, left.ID, now, store.SendResolutionDismissed, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Messages().Get(ctx, left.ID); err != nil {
		t.Fatal(err)
	} else if got.SendLeftByLoop {
		t.Error("a failure the operator dismissed still reads as left by the loop")
	}

	// The resolutions part ways here. A retry that got through means the
	// message did arrive: telling its sender otherwise is how the human
	// reads it twice. The operator's dismissal is them done looking, and
	// says nothing about whether the words landed — the sender is still
	// owed it. The loop's own dismissal is the sender deciding, so there is
	// nothing to tell it.
	stale := &store.Message{TS: now + 5, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "retried", Conversation: store.ConversationGroup, Channel: "fleet"}
	setAside := &store.Message{TS: now + 6, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "dismissed", Conversation: store.ConversationGroup, Channel: "fleet"}
	for _, message := range []*store.Message{stale, setAside} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
		if err := db.Messages().SetSendResult(ctx, message.ID, now, "chat not found"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Messages().ResolveSend(ctx, stale.ID, now, store.SendResolutionDelivered, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Messages().ResolveSend(ctx, setAside.ID, now, store.SendResolutionDismissed, 0); err != nil {
		t.Fatal(err)
	}
	// A resend is the loop dealing with its own failure (#270), so it leaves
	// the list for the same reason a landed retry does: those words arrived.
	saidAgain := &store.Message{TS: now + 7, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "said again", Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, saidAgain); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, saidAgain.ID, now, "chat not found"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Messages().ResolveSend(ctx, saidAgain.ID, now, store.SendResolutionResent, 999); err != nil {
		t.Fatal(err)
	}
	// Which message carried the words the second time is on the row: the
	// reason says a resend happened, this says which one to go and read.
	if got, err := db.Messages().Get(ctx, saidAgain.ID); err != nil {
		t.Fatal(err)
	} else if got.SendResolution != store.SendResolutionResent || got.SendResentAs != 999 {
		t.Errorf("resent row = resolution %q, resent_as %d; want %q and 999",
			got.SendResolution, got.SendResentAs, store.SendResolutionResent)
	}

	byLoop := &store.Message{TS: now + 8, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "dismissed by the loop", Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, byLoop); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, byLoop.ID, now, "chat not found"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Messages().ResolveSend(ctx, byLoop.ID, now, store.SendResolutionDismissedByLoop, 0); err != nil {
		t.Fatal(err)
	}

	afterResolution, err := db.Messages().SendFailuresToTell(ctx, "l1")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterResolution) != 1 || afterResolution[0].Text != "dismissed" {
		got := make([]string, len(afterResolution))
		for i, message := range afterResolution {
			got[i] = message.Text
		}
		t.Errorf("to tell after resolution = %v, want the dismissed one alone", got)
	}

	// The operator's dismissal is told once, and not reminded of: it is no
	// longer the loop's to deal with.
	if err := db.Messages().MarkSendFailuresTold(ctx, []int64{setAside.ID}, now); err != nil {
		t.Fatal(err)
	}
	if reminded, err := db.Messages().SendFailuresToTell(ctx, "l1"); err != nil {
		t.Fatal(err)
	} else if len(reminded) != 0 {
		t.Errorf("a failure the operator dismissed was reminded of: %d rows", len(reminded))
	}

	// A failure a later send claims to resend is not reminded of: the loop
	// hears of that send instead, so it resends the newest link of the
	// chain and the whole chain resolves when it lands.
	resentLost := &store.Message{TS: now + 9, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "lost, then resent", Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, resentLost); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, resentLost.ID, now, "chat not found"); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().MarkSendFailuresTold(ctx, []int64{resentLost.ID}, now); err != nil {
		t.Fatal(err)
	}
	if reminded, err := db.Messages().SendFailuresToTell(ctx, "l1"); err != nil {
		t.Fatal(err)
	} else if len(reminded) != 1 || reminded[0].ID != resentLost.ID {
		t.Fatalf("an unclaimed failure told once is not reminded of: %d rows", len(reminded))
	}
	resend := &store.Message{TS: now + 10, Origin: store.OriginLoop, Author: "terra", FromLoopID: "l1",
		Text: "lost, then resent (again)", Conversation: store.ConversationGroup, Channel: "fleet", ResendsID: resentLost.ID}
	if err := db.Messages().Insert(ctx, resend); err != nil {
		t.Fatal(err)
	}
	if reminded, err := db.Messages().SendFailuresToTell(ctx, "l1"); err != nil {
		t.Fatal(err)
	} else if len(reminded) != 0 {
		t.Errorf("a failure a later send resends was reminded of: %d rows", len(reminded))
	}

	// An empty loop id is not "every message nobody authored".
	unowned, err := db.Messages().SendFailuresToTell(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(unowned) != 0 {
		t.Errorf("empty loop id matched %d rows, want none", len(unowned))
	}
}

// TestSendSuccessUnmarksItsFailure pins that a retry that gets through
// cannot leave a message reading as "told about a failure that is no longer
// there" — the loop must not be told about a message that did arrive.
func TestSendSuccessUnmarksItsFailure(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	message := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "eventually", Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, message.ID, now, "timeout"); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().MarkSendFailuresTold(ctx, []int64{message.ID}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, message.ID, 0, ""); err != nil {
		t.Fatal(err)
	}

	got, err := db.Messages().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].SendFailedAt != 0 || got[0].SendError != "" || got[0].SendFailureToldAt != 0 || got[0].SendFailureTellings != 0 {
		t.Errorf("success left failure state behind: failed=%d err=%q told=%d tellings=%d",
			got[0].SendFailedAt, got[0].SendError, got[0].SendFailureToldAt, got[0].SendFailureTellings)
	}
}

// TestUnresolvedSendFailures pins the four ways the Fleet count could lie: by
// counting a sibling's failures, by going quiet once the loop has been told
// (the difference from UntoldSendFailures), by counting a delivered message
// whose send_failed_at is zero, and by still counting a failure somebody has
// dealt with.
func TestUnresolvedSendFailures(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	dayAgo := now - int64(24*time.Hour/time.Millisecond)

	recent := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "recent", Conversation: store.ConversationGroup, Channel: "fleet"}
	old := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "old", Conversation: store.ConversationGroup, Channel: "fleet"}
	sibling := &store.Message{TS: now, Origin: store.OriginLoop, Author: "iris",
		FromLoopID: "l2", Text: "sibling", Conversation: store.ConversationGroup, Channel: "fleet"}
	delivered := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
		FromLoopID: "l1", Text: "arrived", Conversation: store.ConversationGroup, Channel: "fleet"}
	for _, message := range []*store.Message{recent, old, sibling, delivered} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []struct {
		message *store.Message
		at      int64
	}{{recent, now - 1000}, {old, dayAgo - 1000}, {sibling, now - 1000}} {
		if err := db.Messages().SetSendResult(ctx, fixture.message.ID, fixture.at, "chat not found"); err != nil {
			t.Fatal(err)
		}
	}

	// Age is not the question any more (#269): both of l1's failures count,
	// the day-old one included, and the sibling's does not.
	unresolved, err := db.Messages().UnresolvedSendFailures(ctx, "l1")
	if err != nil {
		t.Fatal(err)
	}
	if unresolved != 2 {
		t.Errorf("count = %d, want 2: l1's two failures, whatever their age", unresolved)
	}
	// And the delivered message, whose send_failed_at is 0, is not among them.
	if unresolved, err := db.Messages().UnresolvedSendFailures(ctx, "l2"); err != nil || unresolved != 1 {
		t.Errorf("sibling count = %d (err %v), want 1", unresolved, err)
	}

	// Being told is the loop's business, not the operator's: the count stays.
	if err := db.Messages().MarkSendFailuresTold(ctx, []int64{recent.ID}, now); err != nil {
		t.Fatal(err)
	}
	if unresolved, err := db.Messages().UnresolvedSendFailures(ctx, "l1"); err != nil || unresolved != 2 {
		t.Errorf("count = %d (err %v) after the loop was told, want 2", unresolved, err)
	}

	// Resolving one is what does take it off the count — and only one.
	resolved, err := db.Messages().ResolveSend(ctx, recent.ID, now, store.SendResolutionDismissed, 0)
	if err != nil || !resolved {
		t.Fatalf("ResolveSend = %v (err %v), want true", resolved, err)
	}
	if unresolved, err := db.Messages().UnresolvedSendFailures(ctx, "l1"); err != nil || unresolved != 1 {
		t.Errorf("count = %d (err %v) after one was resolved, want 1", unresolved, err)
	}
	// The row keeps what failed and why: resolved is not delivered.
	if got, err := db.Messages().Get(ctx, recent.ID); err != nil {
		t.Fatal(err)
	} else if got.SendFailedAt == 0 || got.SendError == "" || got.SendResolvedAt != now ||
		got.SendResolution != store.SendResolutionDismissed || got.SendResentAs != 0 {
		t.Errorf("resolved row = failed_at %d, error %q, resolved_at %d, resolution %q; want the failure kept and the resolution recorded",
			got.SendFailedAt, got.SendError, got.SendResolvedAt, got.SendResolution)
	}

	// Resolving it again is a no-op that says so, which is what makes the
	// operator's second click a 404 rather than a silent success.
	if again, err := db.Messages().ResolveSend(ctx, recent.ID, now+1, store.SendResolutionDelivered, 0); err != nil || again {
		t.Errorf("second ResolveSend = %v (err %v), want false", again, err)
	}
	// As is resolving a message that never failed.
	if got, err := db.Messages().ResolveSend(ctx, delivered.ID, now, store.SendResolutionDelivered, 0); err != nil || got {
		t.Errorf("ResolveSend on a delivered message = %v (err %v), want false", got, err)
	}

	if unresolved, err := db.Messages().UnresolvedSendFailures(ctx, ""); err != nil || unresolved != 0 {
		t.Errorf("empty loop id counted %d rows (err %v), want none", unresolved, err)
	}
}

// TestUndeliveredAgreesWithTheCount is the check the shared predicate exists
// for: the Fleet badge counts a loop's failures and the Undelivered pane lists
// the fleet's, and an operator who clicks a badge showing 3 and finds 2 rows
// has been told two different things by one truth (#263). No type can make
// them agree — tallying the list by loop and comparing it to the count for
// each loop can.
func TestUndeliveredAgreesWithTheCount(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	dayAgo := now - int64(24*time.Hour/time.Millisecond)

	// Two loops with unresolved failures, one resolved failure, one
	// delivered message, and one inbound message nobody sent — every row
	// that could wrongly appear in the list or the count. Age is not among
	// them since #269: the old failure below is as undelivered as the new.
	mk := func(loopID, text string) *store.Message {
		message := &store.Message{TS: now, Origin: store.OriginLoop, Author: loopID,
			FromLoopID: loopID, Text: text, Conversation: store.ConversationGroup, Channel: "fleet"}
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
		return message
	}
	first, second := mk("l1", "first"), mk("l1", "second")
	sibling := mk("l2", "sibling")
	dealtWith := mk("l1", "dealt with")
	mk("l1", "arrived")
	inbound := &store.Message{TS: now, Origin: store.OriginWeb, Author: "operator",
		Text: "inbound", Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, inbound); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().SetSendResult(ctx, inbound.ID, now-500, "never sent"); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		message *store.Message
		at      int64
	}{{first, dayAgo - 1000}, {second, now - 1000}, {sibling, now - 2000}, {dealtWith, now - 3000}} {
		if err := db.Messages().SetSendResult(ctx, fixture.message.ID, fixture.at, "chat not found"); err != nil {
			t.Fatal(err)
		}
	}
	// One of l1's is resolved — retried into a send that got through, or
	// dismissed; the list and the count must both lose exactly that one.
	if resolved, err := db.Messages().ResolveSend(ctx, dealtWith.ID, now, store.SendResolutionDismissed, 0); err != nil || !resolved {
		t.Fatalf("ResolveSend = %v (err %v), want true", resolved, err)
	}

	list, err := db.Messages().Undelivered(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	tally := map[string]int{}
	for _, message := range list {
		tally[message.FromLoopID]++
	}
	for _, loopID := range []string{"l1", "l2"} {
		count, err := db.Messages().UnresolvedSendFailures(ctx, loopID)
		if err != nil {
			t.Fatal(err)
		}
		if tally[loopID] != count {
			t.Errorf("loop %s: the list holds %d, the badge counts %d", loopID, tally[loopID], count)
		}
	}
	if len(list) != 3 {
		t.Fatalf("list holds %d rows, want 3: two of l1's and one of l2's", len(list))
	}

	// Newest failure first: the operator reads the outage that is still
	// happening from the top.
	wantOrder := []int64{second.ID, sibling.ID, first.ID}
	for i, want := range wantOrder {
		if list[i].ID != want {
			t.Fatalf("row %d is message %d, want %d — the list is not newest-failure-first: %v",
				i, list[i].ID, want, wantOrder)
		}
	}

	// And the error text is carried, since it is the whole point of the row.
	if list[0].SendError != "chat not found" {
		t.Errorf("send error = %q, want the stored one", list[0].SendError)
	}

	// Scoped to a loop, the list is the badge's own scope rather than a
	// second query that agrees with it by luck (#281): for each loop the
	// rows are exactly the fleet-wide list narrowed to that loop, in the
	// same order, and as many as the badge counts.
	for _, loopID := range []string{"l1", "l2"} {
		var want []int64
		for _, message := range list {
			if message.FromLoopID == loopID {
				want = append(want, message.ID)
			}
		}
		scoped, err := db.Messages().Undelivered(ctx, loopID)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]int64, 0, len(scoped))
		for _, message := range scoped {
			got = append(got, message.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("loop %s: scoped list is %v, want the fleet list narrowed to it, %v", loopID, got, want)
		}
		count, err := db.Messages().UnresolvedSendFailures(ctx, loopID)
		if err != nil {
			t.Fatal(err)
		}
		if len(scoped) != count {
			t.Errorf("loop %s: scoped list holds %d, the badge counts %d", loopID, len(scoped), count)
		}
	}

	// An id nothing matches is an empty list, not the fleet — the store's
	// half of the scope. Telling the caller their id was wrong is the
	// route's job, and it does it with a 404 before reaching here, because
	// down here silence and a healthy loop are the same answer.
	if none, err := db.Messages().Undelivered(ctx, "no-such-loop"); err != nil || len(none) != 0 {
		t.Errorf("unknown loop id listed %d rows (err %v), want none", len(none), err)
	}
}

// TestResolveResendsWalksTheChain: an outage can cost a loop several
// attempts at one set of words, each resending the last, and the send that
// finally arrives ends all of them (#270). The first link is the one that
// matters: it was reported to the loop before its own resend failed, so
// nothing will ever name it to the loop again — a walk that stopped at the
// nearest claim would leave it on the operator's list forever.
func TestResolveResendsWalksTheChain(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	say := func(text string, resends int64) *store.Message {
		message := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
			FromLoopID: "l1", Text: text, Conversation: store.ConversationGroup, Channel: "fleet",
			ResendsID: resends}
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
		return message
	}
	first := say("the deploy is wedged", 0)
	second := say("the deploy is wedged (again)", first.ID)
	third := say("the deploy is wedged (again, again)", second.ID)
	unrelated := say("something else entirely", 0)
	for _, message := range []*store.Message{first, second, unrelated} {
		if err := db.Messages().SetSendResult(ctx, message.ID, now, "chat not found"); err != nil {
			t.Fatal(err)
		}
	}

	// The third send is the one that got through.
	resolved, err := db.Messages().ResolveResends(ctx, third.ID, now, store.SendResolutionResent)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != 2 {
		t.Errorf("resolved %d failures, want both links of the chain", resolved)
	}
	for _, message := range []*store.Message{first, second} {
		got, err := db.Messages().Get(ctx, message.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.SendResolvedAt == 0 || got.SendResolution != store.SendResolutionResent {
			t.Errorf("%q resolved as %q at %d; want resent", message.Text, got.SendResolution, got.SendResolvedAt)
		}
		// The message that arrived, not the next attempt: an operator
		// reading either failure wants the words that landed.
		if got.SendResentAs != third.ID {
			t.Errorf("%q names %d as the resend, want %d", message.Text, got.SendResentAs, third.ID)
		}
	}
	// Nothing outside the chain is touched.
	if got, err := db.Messages().Get(ctx, unrelated.ID); err != nil {
		t.Fatal(err)
	} else if got.SendResolvedAt != 0 {
		t.Error("a failure the chain never named was resolved with it")
	}
	// And a message that resends nothing resolves nothing.
	if resolved, err := db.Messages().ResolveResends(ctx, unrelated.ID, now, store.SendResolutionResent); err != nil || resolved != 0 {
		t.Errorf("ResolveResends on a message that resends nothing = %d (err %v), want 0", resolved, err)
	}
}

// A dismissal walks the chain as a resend does, but names no resend:
// nothing arrived (#1586).
func TestResolveResendsDismissesTheChain(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	var chain []*store.Message
	resends := int64(0)
	for _, text := range []string{"the build is stuck", "the build is stuck (again)", "the build is stuck (again, again)"} {
		message := &store.Message{TS: now, Origin: store.OriginLoop, Author: "terra",
			FromLoopID: "l1", Text: text, Conversation: store.ConversationGroup, Channel: "fleet",
			ResendsID: resends}
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatal(err)
		}
		if err := db.Messages().SetSendResult(ctx, message.ID, now, "telegram 502: Bad Gateway"); err != nil {
			t.Fatal(err)
		}
		chain, resends = append(chain, message), message.ID
	}
	last := chain[len(chain)-1]
	if _, err := db.Messages().ResolveSend(ctx, last.ID, now, store.SendResolutionDismissedByLoop, 0); err != nil {
		t.Fatal(err)
	}
	resolved, err := db.Messages().ResolveResends(ctx, last.ID, now, store.SendResolutionDismissedByLoop)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != 2 {
		t.Errorf("dismissed %d earlier attempts, want both", resolved)
	}
	for _, message := range chain {
		got, err := db.Messages().Get(ctx, message.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.SendResolution != store.SendResolutionDismissedByLoop || got.SendResentAs != 0 {
			t.Errorf("%q resolved as %q naming %d; want dismissed_by_loop naming none",
				message.Text, got.SendResolution, got.SendResentAs)
		}
	}
}

// A reply target learned after ingest is taken by the row once (#424). Two
// pollers may both learn it, and only the first to adopt it delivers.
func TestAdoptReplyTargetOnce(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	if _, err := db.Messages().SightedReplyTarget(ctx, "k1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no sighting yet: err = %v, want ErrNotFound", err)
	}
	if _, err := db.Messages().AdoptReplyTarget(ctx, "k1", 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("adopting before the row exists: err = %v, want ErrNotFound", err)
	}
	if err := db.Messages().RecordSighting(ctx, "k1", "l1", -100, 11, 0, 1000); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().RecordSighting(ctx, "k1", "l2", -100, 512, 7, 1001); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Messages().SightedReplyTarget(ctx, "k1"); err != nil || got != 7 {
		t.Fatalf("sighted target = %d, %v; want the one l2 resolved, 7", got, err)
	}

	row := &store.Message{TS: 1002, Origin: store.OriginTelegramGroup, Author: "operator",
		Text: "it seems out of date", TGChatID: -100, TGMessageID: 11, TGBotLoopID: "l1", TGKey: "k1",
		Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, row); err != nil {
		t.Fatal(err)
	}
	adopted, err := db.Messages().AdoptReplyTarget(ctx, "k1", 7)
	if err != nil || adopted.ID != row.ID || adopted.ReplyToID != 7 {
		t.Fatalf("first adopt = %+v, %v; want row %d with target 7", adopted, err, row.ID)
	}
	if _, err := db.Messages().AdoptReplyTarget(ctx, "k1", 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second adopt: err = %v, want ErrNotFound", err)
	}
}

// A Slack message is one row whichever loop's app stores it: Slack gives
// every app the same channel and ts for it, and the pair is unique. Other
// messages carry no pair and are never caught by it.
func TestSlackMessageIsKeyedByChannelAndTS(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	heard := func(channel, ts string) *store.Message {
		return &store.Message{TS: 1, Origin: store.OriginSlackChannel, Author: "alice", Text: "hi",
			Conversation: store.ConversationGroup, Channel: "fleet", SlackChannelID: channel, SlackTS: ts}
	}
	first := heard("C0FLEET", "1727600000.000100")
	if err := db.Messages().Insert(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().Insert(ctx, heard("C0FLEET", "1727600000.000100")); !errors.Is(err, store.ErrDuplicate) {
		t.Fatalf("a second app storing the same message = %v, want ErrDuplicate", err)
	}
	if err := db.Messages().Insert(ctx, heard("C0OTHER", "1727600000.000100")); err != nil {
		t.Fatalf("the same ts in another channel is another message: %v", err)
	}
	for range 2 {
		if err := db.Messages().Insert(ctx, &store.Message{TS: 2, Origin: store.OriginWeb, Author: "enes",
			Text: "hi", Conversation: store.ConversationGroup, Channel: "fleet"}); err != nil {
			t.Fatalf("a message with no Slack identity was caught by its key: %v", err)
		}
	}

	found, err := db.Messages().BySlackTS(ctx, "C0FLEET", "1727600000.000100")
	if err != nil || found.ID != first.ID || found.SlackChannelID != "C0FLEET" || found.SlackTS != "1727600000.000100" {
		t.Fatalf("BySlackTS = %+v, %v; want message %d", found, err, first.ID)
	}
	if _, err := db.Messages().BySlackTS(ctx, "", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("BySlackTS with no identity = %v, want ErrNotFound", err)
	}
}

// A correction is stored once whichever loop's bot or app reports the edit
// first, by its edit key, and reads back pointing at what it corrects. The
// original records when it was edited and deleted, keeps its text through
// an edit, and loses it on a deletion, as do the corrections that edited
// it (ADR-0055).
func TestACorrectionIsKeyedByItsEdit(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	original := &store.Message{TS: 1, Origin: store.OriginSlackChannel, Author: "alice", Text: "ship friday",
		Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, original); err != nil {
		t.Fatal(err)
	}
	correction := func(key string) *store.Message {
		return &store.Message{TS: 2, Origin: store.OriginSlackChannel, Author: "alice", Text: "ship monday",
			Conversation: store.ConversationGroup, Channel: "fleet", EditOf: original.ID, EditKind: store.EditEdited, EditKey: key}
	}
	first := correction("slack:1:1727600000.000200")
	if err := db.Messages().Insert(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := db.Messages().Insert(ctx, correction("slack:1:1727600000.000200")); !errors.Is(err, store.ErrDuplicate) {
		t.Fatalf("a second app storing the same edit = %v, want ErrDuplicate", err)
	}
	if err := db.Messages().Insert(ctx, correction("slack:1:1727600000.000300")); err != nil {
		t.Fatalf("a later edit of the same message is another correction: %v", err)
	}
	if got, err := db.Messages().Get(ctx, first.ID); err != nil || got.EditOf != original.ID || got.EditKind != store.EditEdited {
		t.Fatalf("the correction reads back %+v, %v", got, err)
	}

	if err := db.Messages().MarkEdited(ctx, original.ID, store.EditEdited, 10); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.Messages().Get(ctx, original.ID); got.Text != "ship friday" || got.EditedAt != 10 {
		t.Fatalf("the edited original reads %+v; want its text kept, edited at 10", got)
	}
	if err := db.Messages().MarkEdited(ctx, original.ID, store.EditDeleted, 20); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.Messages().Get(ctx, original.ID); got.Text != "" || got.EditedAt != 10 || got.DeletedAt != 20 {
		t.Fatalf("the deleted original reads %+v; want no text, edited at 10 and deleted at 20", got)
	}
	if got, _ := db.Messages().Get(ctx, first.ID); got.Text != "" || got.EditOf != original.ID {
		t.Fatalf("an edit of the deleted original reads %+v; want its words gone too", got)
	}
	for _, kind := range []string{store.EditEdited, store.EditDeleted} {
		if err := db.Messages().MarkEdited(ctx, 999, kind, 30); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("marking no message %s = %v, want ErrNotFound", kind, err)
		}
	}
}

// TestListPrivateThreads pins the per-person private queries (#720): a
// person's dm rows come back under every name they had and no one else's,
// and the threads list each person once per kind, newest first, with the
// owner_dm rows older than #703 as one thread that records nobody.
func TestListPrivateThreads(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	for i, message := range []*store.Message{
		{TS: now, Origin: store.OriginTelegramDM, Author: "owner", Text: "before #703",
			Conversation: store.ConversationOwnerDM, ConversationLoopID: "l1"},
		{TS: now + 1, Origin: store.OriginTelegramDM, Author: "ada", Text: "as ada",
			Conversation: "dm:ada", ConversationLoopID: "l1", DMPerson: "tg:1"},
		{TS: now + 2, Origin: store.OriginTelegramDM, Author: "owner", Text: "stamped",
			Conversation: store.ConversationOwnerDM, ConversationLoopID: "l1", DMPerson: "tg:9"},
		{TS: now + 3, Origin: store.OriginTelegramDM, Author: "bob", Text: "bob",
			Conversation: "dm:bob", ConversationLoopID: "l1", DMPerson: "tg:2"},
		{TS: now + 4, Origin: store.OriginTelegramDM, Author: "ada", Text: "as lovelace",
			Conversation: "dm:lovelace", ConversationLoopID: "l1", DMPerson: "tg:1"},
		{TS: now + 5, Origin: store.OriginTelegramDM, Author: "ada", Text: "other loop",
			Conversation: "dm:lovelace", ConversationLoopID: "l2", DMPerson: "tg:1"},
		{TS: now + 6, Origin: store.OriginWeb, Author: "operator", Text: "control room",
			Conversation: store.ConversationControlRoom, ConversationLoopID: "l1"},
	} {
		if err := db.Messages().Insert(ctx, message); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	got, err := db.Messages().ListDM(ctx, "l1", "tg:1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "as lovelace" || got[1].Text != "as ada" {
		t.Fatalf("ListDM(l1, tg:1) = %d messages (%+v), want both names' 2 newest-first", len(got), got)
	}

	threads, err := db.Messages().ListPrivateThreads(ctx, "l1")
	if err != nil {
		t.Fatal(err)
	}
	want := []store.PrivateThread{
		{Conversation: store.DMDestinationPrefix, DMPerson: "tg:1", LastAt: now + 4},
		{Conversation: store.DMDestinationPrefix, DMPerson: "tg:2", LastAt: now + 3},
		{Conversation: store.ConversationOwnerDM, DMPerson: "tg:9", LastAt: now + 2},
		{Conversation: store.ConversationOwnerDM, DMPerson: "", LastAt: now},
	}
	if !reflect.DeepEqual(threads, want) {
		t.Fatalf("ListPrivateThreads(l1) = %+v, want %+v", threads, want)
	}

	threads, err = db.Messages().ListPrivateThreads(ctx, "l3")
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 0 {
		t.Fatalf("ListPrivateThreads(l3) = %+v, want none for a loop with no private messages", threads)
	}
}

// A loop that drops a group message says nothing of the other loops it
// reached, so each drop is recorded under its own loop, once (#1205).
func TestAMessageIsDroppedPerLoopOnce(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	message := &store.Message{TS: 1, Origin: store.OriginTelegramGroup, Author: "alice", Text: "crash me",
		Conversation: store.ConversationGroup, Channel: "fleet"}
	if err := db.Messages().Insert(ctx, message); err != nil {
		t.Fatal(err)
	}
	for _, loopID := range []string{"terra", "terra", "iris"} {
		if err := db.Messages().MarkDropped(ctx, message.ID, loopID); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.Messages().Get(ctx, message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.DroppedBy, []string{"terra", "iris"}) {
		t.Fatalf("dropped_by = %v, want [terra iris]", got.DroppedBy)
	}
}
