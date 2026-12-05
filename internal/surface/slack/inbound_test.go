package slack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/route"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
	"github.com/enes-alatas/rulo/internal/users"
)

// deliveries records what the router hands each loop.
type deliveries struct {
	mu  sync.Mutex
	got map[string][]loop.Envelope
}

func (d *deliveries) Deliver(loopID string, env loop.Envelope) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.got[loopID] = append(d.got[loopID], env)
	return true
}

func (d *deliveries) count(loopID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.got[loopID])
}

// inboundFixture is an adapter over a real store with two Slack loops, terra
// and milo, and one allowed sender, alice. users.info answers from a stand-in
// Web API.
func inboundFixture(t *testing.T) (*Adapter, store.Store, *deliveries) {
	t.Helper()
	return inboundFixtureLogging(t, io.Discard)
}

// inboundFixtureLogging is inboundFixture, logging to out.
func inboundFixtureLogging(t *testing.T, out io.Writer) (*Adapter, store.Store, *deliveries) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, name := range []string{"terra", "milo"} {
		if err := db.Loops().Create(ctx, &store.Loop{ID: "loop_" + name, Name: name, Status: store.StatusActive,
			WorkspaceMode: "none", Pacing: "fixed", Runtime: store.RuntimeBare}); err != nil {
			t.Fatal(err)
		}
		botUser := "U0" + name
		if _, err := db.Loops().Edit(ctx, "loop_"+name, store.LoopEdit{Slack: &store.SlackIdentity{
			AppToken: "xapp-synthetic-" + name, BotToken: "xoxb-synthetic-" + name,
			BotUserID: botUser, BotName: name, TeamID: "T0ACME", TeamName: "Acme"}, UpdatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	// both apps carry the channel fleet in C0FLEET, as an operator bound it
	if err := db.Channels().Create(ctx, &store.Channel{Name: "fleet", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"loop_terra", "loop_milo"} {
		if err := db.Channels().AddLoop(ctx, "fleet", id, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Rooms().Bind(ctx, id, store.SurfaceSlack, "C0FLEET", "fleet", 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SlackSenders().Create(ctx, &store.SlackSender{SlackUserID: "U0ALICE", TeamID: "T0ACME",
		Username: "alice", Display: "Alice", Status: store.SenderAllowed, CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{
			"id": r.FormValue("user"), "team_id": "T0ACME", "name": "bob",
			"profile": map[string]any{"display_name": "Bob"}}})
	}))
	t.Cleanup(web.Close)
	log := slog.New(slog.NewTextHandler(out, nil))
	got := &deliveries{got: map[string][]loop.Envelope{}}
	publisher := bus.New()
	adapter := New(db, publisher, route.New(db, publisher, got, log), log, web.URL)
	return adapter, db, got
}

func channelEvent(user, text, ts string) json.RawMessage {
	payload, _ := json.Marshal(map[string]any{"team_id": "T0ACME", "event": map[string]any{
		"type": "message", "channel_type": "channel", "channel": "C0FLEET", "user": user, "text": text, "ts": ts}})
	return payload
}

// Slack writes a mention as the user's id in brackets. A loop's app becomes
// @ and the loop's name, which is what the router addresses by; a sender
// Spool knows becomes their handle; everything else reads as Slack shows it.
func TestReadableMarkup(t *testing.T) {
	adapter, _, _ := inboundFixture(t)
	cases := []struct{ in, want string }{
		{"<@U0terra> status?", "@terra status?"},
		{"<@U0terra|terra> and <@U0milo>", "@terra and @milo"},
		{"ask <@U0ALICE>", "ask @alice"},
		{"ask <@U0NOBODY|carol>", "ask @carol"},
		{"ask <@U0NOBODY>", "ask @U0NOBODY"},
		{"in <#C0FLEET|fleet>", "in #fleet"},
		{"<!here> heads up", "@here heads up"},
		{"<!subteam^S0DEV|@devs> review", "@devs review"},
		{"see <https://example.com/pr/1|the PR>", "see the PR (https://example.com/pr/1)"},
		{"see <https://example.com/pr/1>", "see https://example.com/pr/1"},
		{"a &lt;b&gt; &amp;&amp; c", "a <b> && c"},
		{"&lt;@U0terra&gt;", "<@U0terra>"},
	}
	for _, testCase := range cases {
		if got := adapter.readable(context.Background(), testCase.in); got != testCase.want {
			t.Errorf("readable(%q) = %q, want %q", testCase.in, got, testCase.want)
		}
	}
}

// Both loops' apps are in the channel, so both hear every message in it, and
// Slack gives both the same ts. One row is stored and each mentioned loop is
// delivered it once, however the two links interleave (ADR-0020).
func TestTwoAppsInOneChannelIngestOnce(t *testing.T) {
	adapter, db, got := inboundFixture(t)
	event := channelEvent("U0ALICE", "<@U0terra> <@U0milo> status please", "1727600000.000100")
	var wg sync.WaitGroup
	for _, loopID := range []string{"loop_terra", "loop_milo"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			adapter.ingest(context.Background(), &link{loopID: loopID}, event)
		}()
	}
	wg.Wait()
	msgs, err := db.Messages().List(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("stored %d rows, want 1", len(msgs))
	}
	if msgs[0].Text != "@terra @milo status please" || msgs[0].Author != "alice" ||
		msgs[0].Origin != store.OriginSlackChannel || msgs[0].Conversation != store.ConversationGroup {
		t.Errorf("stored %+v", msgs[0])
	}
	if got.count("loop_terra") != 1 || got.count("loop_milo") != 1 {
		t.Errorf("deliveries: terra %d, milo %d; want 1 each", got.count("loop_terra"), got.count("loop_milo"))
	}
}

// What no human said is never ingested: a bot's post, which is how every
// loop's own mirrored words come back to the other apps, an edit, and the
// app's own user.
func TestIngestDropsWhatNoHumanSaid(t *testing.T) {
	adapter, db, _ := inboundFixture(t)
	for _, event := range []map[string]any{
		{"type": "message", "channel_type": "channel", "channel": "C0FLEET", "user": "U0milo", "bot_id": "B0MILO", "text": "@terra hi", "ts": "1.1"},
		{"type": "message", "subtype": "message_changed", "channel_type": "channel", "channel": "C0FLEET", "text": "@terra hi", "ts": "1.2"},
		{"type": "message", "channel_type": "channel", "channel": "C0FLEET", "user": "U0terra", "text": "@terra hi", "ts": "1.3"},
		{"type": "message", "channel_type": "channel", "channel": "C0FLEET", "user": "U0ALICE", "text": "  ", "ts": "1.4"},
	} {
		payload, _ := json.Marshal(map[string]any{"team_id": "T0ACME", "event": event})
		adapter.ingest(context.Background(), &link{loopID: "loop_terra"}, payload)
	}
	if msgs, _ := db.Messages().List(context.Background(), 10); len(msgs) != 0 {
		t.Fatalf("stored %d rows from no human, want none: %+v", len(msgs), msgs[0])
	}
}

// A loop's app binds no channel by itself (ADR-0068): a Slack channel it
// first hears an allowed sender in is recorded unbound and nothing is
// ingested, while the channel the operator bound carries its hub channel.
func TestAppHearsOnlyTheChannelsBound(t *testing.T) {
	adapter, db, _ := inboundFixture(t)
	ctx := context.Background()
	heard := &link{loopID: "loop_terra"}
	unbound, _ := json.Marshal(map[string]any{"team_id": "T0ACME", "event": map[string]any{
		"type": "message", "channel_type": "channel", "channel": "C0NEW", "user": "U0ALICE", "text": "first", "ts": "1.1"}})
	adapter.ingest(ctx, heard, unbound)
	rooms, err := db.Rooms().List(ctx, "loop_terra")
	if err != nil {
		t.Fatal(err)
	}
	var recorded bool
	for _, room := range rooms {
		if room.RoomID == "C0NEW" {
			recorded = true
			if room.Channel != "" {
				t.Errorf("the first channel heard bound itself to %q", room.Channel)
			}
		}
	}
	if !recorded {
		t.Error("the new channel was not recorded for the operator to bind")
	}
	adapter.ingest(ctx, heard, channelEvent("U0ALICE", "second", "1.2"))
	if msgs, _ := db.Messages().List(ctx, 10); len(msgs) != 1 || msgs[0].Text != "second" || msgs[0].Channel != "fleet" {
		t.Fatalf("stored %+v, want the bound channel's message only, in fleet", msgs)
	}
	if status := heard.status(); status["ignored_events"] != 1 {
		t.Errorf("ignored_events = %v, want 1", status["ignored_events"])
	}
}

// A sender Spool does not allow reaches nobody and is registered nowhere,
// in a channel or a DM (ADR-0051). A link code they send the app in a DM,
// and their YES, make them an allowed sender, under the name Slack gives.
func TestAStrangerIsRegisteredOnlyByALink(t *testing.T) {
	adapter, db, got := inboundFixture(t)
	ctx := context.Background()
	imEvent := func(text, ts string) json.RawMessage {
		payload, _ := json.Marshal(map[string]any{"team_id": "T0ACME", "event": map[string]any{
			"type": "message", "channel_type": "im", "channel": "D0BOB", "user": "U0BOB", "text": text, "ts": ts}})
		return payload
	}
	adapter.ingest(ctx, &link{loopID: "loop_terra"}, channelEvent("U0BOB", "<@U0terra> hi", "1.1"))
	adapter.ingest(ctx, &link{loopID: "loop_terra"}, imEvent("hello?", "1.2"))
	if _, err := db.SlackSenders().Get(ctx, "U0BOB"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a stranger was registered: %v", err)
	}
	if msgs, _ := db.Messages().List(ctx, 10); len(msgs) != 0 || got.count("loop_terra") != 0 {
		t.Errorf("a stranger's message was stored or delivered")
	}

	if err := db.Users().Create(ctx, &store.User{ID: "u-bea", Name: "bea", Role: store.RoleMember,
		PasswordHash: "x", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	code, _, err := (&users.Users{Store: db}).NewLinkCode(ctx, "u-bea", store.SurfaceSlack)
	if err != nil {
		t.Fatal(err)
	}
	adapter.ingest(ctx, &link{loopID: "loop_terra"}, imEvent(code, "1.3"))
	adapter.ingest(ctx, &link{loopID: "loop_terra"}, imEvent("YES", "1.4"))
	sender, err := db.SlackSenders().Get(ctx, "U0BOB")
	if err != nil || sender.Status != store.SenderAllowed || sender.Username != "bob" || sender.Display != "Bob" ||
		sender.TeamID != "T0ACME" {
		t.Fatalf("after the code and YES, the sender is %+v, %v", sender, err)
	}
	if msgs, _ := db.Messages().List(ctx, 10); len(msgs) != 0 {
		t.Errorf("the code or the YES was stored as a message: %d", len(msgs))
	}
}
