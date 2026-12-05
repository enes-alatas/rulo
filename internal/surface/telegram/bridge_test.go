package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/route"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
	"github.com/enes-alatas/rulo/internal/surface/outbound"
)

// A group's ingest election only counts bots whose binding predates the
// message, so pollers racing on one message read the same candidate set.
func TestBoundBefore(t *testing.T) {
	const msgDate = 1_700_000_000 // seconds, Telegram's clock

	cases := []struct {
		name      string
		boundAtMS int64
		want      bool
	}{
		{"never recorded, so from before the rule existed", 0, true},
		{"bound well before the message", (msgDate - 3600) * 1000, true},
		{"bound just outside the settle margin", (msgDate - int64(defaultBindSettle.Seconds()) - 1) * 1000, true},
		{"bound inside the settle margin", (msgDate - 1) * 1000, false},
		{"bound while handling this very message", msgDate * 1000, false},
		{"bound after the message, catching up on a backlog", (msgDate + 60) * 1000, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := boundBefore(testCase.boundAtMS, msgDate, defaultBindSettle)
			if got != testCase.want {
				t.Fatalf("boundBefore(bound_at=%d, date=%d) = %v, want %v",
					testCase.boundAtMS, msgDate, got, testCase.want)
			}
		})
	}
	if defaultBindSettle <= 0 {
		t.Fatalf("defaultBindSettle must be positive, got %v", time.Duration(defaultBindSettle))
	}
}

// laterCaptureStore answers OwnerDMChat with a chat that "DMed the bot"
// after a send was accepted — what the bridge would deliver to if it ever
// re-resolved instead of honoring the pinned chat. Every other store method
// panics via the embedded nil interfaces: delivery must not need them.
type laterCaptureStore struct{ store.Store }

// noPolls is a poll store holding none: every message mirrored is a post.
type noPolls struct{ store.PollStore }

func (noPolls) Get(context.Context, int64) (*store.Poll, error) { return nil, store.ErrNotFound }

func (laterCaptureStore) Polls() store.PollStore { return noPolls{} }
func (queueFullStore) Polls() store.PollStore    { return noPolls{} }
func (settleStore) Polls() store.PollStore       { return noPolls{} }

func (laterCaptureStore) Messages() store.MessageStore { return laterCaptureMessages{} }
func (laterCaptureStore) Loops() store.LoopStore       { return telegramLoops{} }

// telegramLoops answers every loop as one on Telegram, which is all a
// delivery reads a loop for.
type telegramLoops struct{ store.LoopStore }

func (telegramLoops) Get(_ context.Context, id string) (*store.Loop, error) {
	return &store.Loop{ID: id, TGBotToken: "synthetic-" + id}, nil
}

type laterCaptureMessages struct{ store.MessageStore }

func (laterCaptureMessages) OwnerDMChat(context.Context, string) (int64, error) {
	return 99, nil // chat B, the capture newer than the accepted send
}

// An owner_dm send accepted for one chat must be delivered to that chat even
// when another human's DM becomes the newest capture between send acceptance
// and bridge delivery (ADR-0025). The stub store reports the newer capture,
// so this fails if the bridge ever resolves OwnerDMChat again instead of
// using the chat route.Send pinned on the payload.
func TestOwnerDMDeliveryUsesPinnedChat(t *testing.T) {
	bot := &poller{loopID: "l1", sendCh: make(chan sendReq, 4)}
	br := withLedger(&Bridge{
		store:   laterCaptureStore{},
		log:     slog.Default(),
		pollers: map[string]*poller{"l1": bot},
	})

	br.mirrorMessage(context.Background(), &route.MessagePayload{
		Message: store.Message{
			Origin:             store.OriginLoop,
			FromLoopID:         "l1",
			Conversation:       store.ConversationOwnerDM,
			ConversationLoopID: "l1",
			Text:               "answer for A",
		},
		OwnerDMChat: 42, // chat A, resolved when the send was accepted
	})

	select {
	case req := <-bot.sendCh:
		if req.chatID != 42 {
			t.Fatalf("owner_dm delivered to chat %d, want the pinned 42", req.chatID)
		}
	default:
		t.Fatal("owner_dm send was not delivered at all")
	}
}

// queueFullStore records what the bridge writes when it cannot queue a
// send. Every other store method panics via the embedded nil interfaces.
type queueFullStore struct {
	store.Store
	msgs   *queueFullMessages
	events *queueFullEvents
}

func (fake queueFullStore) Messages() store.MessageStore { return fake.msgs }
func (fake queueFullStore) Events() store.EventStore     { return fake.events }
func (fake queueFullStore) Loops() store.LoopStore       { return telegramLoops{} }

type queueFullMessages struct {
	store.MessageStore
	failedID int64
	sendErr  string
}

func (messages *queueFullMessages) SetSendResult(_ context.Context, id, _ int64, sendErr string) error {
	messages.failedID, messages.sendErr = id, sendErr
	return nil
}

type queueFullEvents struct {
	store.EventStore
	got []*store.Event
}

func (events *queueFullEvents) Insert(_ context.Context, ev *store.Event) (int64, error) {
	events.got = append(events.got, ev)
	return int64(len(events.got)), nil
}

// A send whose bot queue has no room is a send failure, recorded where any
// other is: on the row and on the loop's timeline. Before, the first chunk
// was dropped with its recordFor, and the row read as in flight until the
// next restart blamed the restart for it.
func TestQueueFullIsASendFailure(t *testing.T) {
	bot := &poller{loopID: "l1", sendCh: make(chan sendReq)} // no room at all
	st := queueFullStore{msgs: &queueFullMessages{}, events: &queueFullEvents{}}
	br := withLedger(&Bridge{
		store:   st,
		log:     slog.Default(),
		bus:     bus.New(),
		pollers: map[string]*poller{"l1": bot},
	})

	br.mirrorMessage(context.Background(), &route.MessagePayload{
		Message: store.Message{
			ID:                 7,
			Origin:             store.OriginLoop,
			FromLoopID:         "l1",
			Conversation:       store.ConversationOwnerDM,
			ConversationLoopID: "l1",
			Text:               "never queued",
			Mirror:             store.MirrorPending,
		},
		OwnerDMChat: 42,
	})

	if st.msgs.failedID != 7 || st.msgs.sendErr != outbound.ErrQueueFull {
		t.Fatalf("row failure = (%d, %q), want (7, %q)", st.msgs.failedID, st.msgs.sendErr, outbound.ErrQueueFull)
	}
	if len(st.events.got) != 1 || st.events.got[0].Subtype != "send_failed" {
		t.Fatalf("timeline events = %+v, want one send_failed", st.events.got)
	}
}

// loginStore serves loop rows by id and records timeline events. Every other
// store method panics via the embedded nil interfaces.
type loginStore struct {
	store.Store
	loops  loginLoops
	events *queueFullEvents
}

func (fake loginStore) Loops() store.LoopStore   { return fake.loops }
func (fake loginStore) Events() store.EventStore { return fake.events }

type loginLoops struct {
	store.LoopStore
	rows map[string]*store.Loop
}

func (loops loginLoops) Get(_ context.Context, id string) (*store.Loop, error) {
	return loops.rows[id], nil
}

// List lists no loop, so a started bridge runs only the pollers a test
// placed.
func (loops loginLoops) List(context.Context) ([]*store.Loop, error) { return nil, nil }

// A notice published the moment Start returns reaches the owner: the hub
// starts listening right after, and a loop recovering at once used to clear
// its problem before the mirror had subscribed, so the owner never heard
// that the workstation was up again (#1006).
func TestANoticePublishedAsStartReturnsIsSent(t *testing.T) {
	const owner, chat = 6200, 6200
	bot := &poller{loopID: "alpha", sendCh: make(chan sendReq, 1)}
	st := loginStore{loops: loginLoops{rows: map[string]*store.Loop{
		"alpha": {ID: "alpha", Name: "alpha", TGBotToken: "alpha", OwnerTGUserID: owner, OwnerDMChatID: chat},
	}}, events: &queueFullEvents{}}
	br := withLedger(&Bridge{store: st, log: slog.Default(), bus: bus.New(),
		pollers: map[string]*poller{"alpha": bot}})
	br.Start(context.Background())
	defer br.Stop(context.Background())

	br.bus.Publish(bus.Item{Kind: bus.KindLoopProblem, LoopID: "alpha", Payload: &surface.ProblemNotice{
		LoopID: "alpha", LoopName: "alpha", Symptom: store.SymptomWorkstationDown}})
	select {
	case req := <-bot.sendCh:
		if req.chatID != chat || !strings.Contains(req.text, "workstation is up again") {
			t.Fatalf("sent %q to chat %d, want the up notice to the owner's %d", req.text, req.chatID, chat)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the notice published as Start returned was never sent")
	}
}

// One refused login stops every loop that shares it, each at its own next
// turn, and the owner hears about it once (#419): from the first loop that
// can reach them privately, with the all-clear in the same chat, whichever
// loop gets through first. A loop that cannot reach them leaves the telling
// to the next, and a login that fails separately is a separate notice.
func TestLoginNoticeOncePerOwnerPerOutage(t *testing.T) {
	const owner, chat = 6100, 6100
	bots := map[string]*poller{}
	rows := map[string]*store.Loop{}
	for _, id := range []string{"nochat", "alpha", "beta", "boxed"} {
		bots[id] = &poller{loopID: id, sendCh: make(chan sendReq, 4)}
		rows[id] = &store.Loop{ID: id, Name: id, TGBotToken: id, OwnerTGUserID: owner, OwnerDMChatID: chat}
	}
	rows["nochat"].OwnerDMChatID = 0
	st := loginStore{loops: loginLoops{rows: rows}, events: &queueFullEvents{}}
	br := withLedger(&Bridge{store: st, log: slog.Default(), bus: bus.New(), pollers: bots,
		loginTold: map[loginOutage]loginTeller{}})

	refused := func(id string, host bool) {
		br.noticeLogin(context.Background(), &surface.LoginNotice{
			LoopID: id, LoopName: id, Refused: true, Sentence: "OAuth session expired", HostLogin: host})
	}
	works := func(id string, host bool) {
		br.noticeLogin(context.Background(), &surface.LoginNotice{LoopID: id, LoopName: id, HostLogin: host})
	}
	sent := func() map[string]string {
		got := map[string]string{}
		for id, bot := range bots {
			select {
			case req := <-bot.sendCh:
				if req.chatID != chat {
					t.Fatalf("%s's notice went to chat %d, want the owner's %d", id, req.chatID, chat)
				}
				got[id] = req.text
			default:
			}
		}
		return got
	}

	refused("nochat", true)
	if got := sent(); len(got) != 0 {
		t.Fatalf("a loop with no private chat sent %v", got)
	}
	if n := len(st.events.got); n != 1 || !strings.Contains(st.events.got[0].Payload, `"sent":false`) {
		t.Fatalf("timeline events = %+v, want one unsent owner_notice", st.events.got)
	}

	refused("alpha", true)
	refused("beta", true)
	got := sent()
	if len(got) != 1 || !strings.Contains(got["alpha"], "alpha has stopped") ||
		!strings.Contains(got["alpha"], "Every bare loop") {
		t.Fatalf("after two refusals of the host login: sent %v, want alpha's notice alone", got)
	}

	refused("boxed", false)
	if got := sent(); len(got) != 1 || !strings.Contains(got["boxed"], "Sign in with Claude") {
		t.Fatalf("a refused hub token beside a refused host login: sent %v, want boxed's own notice", got)
	}

	works("beta", true)
	works("nochat", true)
	if got := sent(); len(got) != 1 || !strings.Contains(got["alpha"], "works again") {
		t.Fatalf("after the host login worked again: sent %v, want one all-clear in alpha's chat", got)
	}
	refused("beta", true)
	if got := sent(); len(got) != 1 || got["beta"] == "" {
		t.Fatalf("a refusal after the all-clear is a new outage: sent %v, want beta's notice", got)
	}
}

// withLedger gives a bridge built field by field the ledger NewBridge would.
func withLedger(br *Bridge) *Bridge {
	br.ledger = &outbound.Ledger{Store: br.store, Bus: br.bus, Log: br.log, Surface: "telegram"}
	return br
}

// settleMessages records how a send was settled, writing only through a
// live context the way the SQLite store does. Every other method panics via
// the embedded nil interface.
type settleMessages struct {
	store.MessageStore
	mirrored bool
	ref      int64
	sendErr  string
}

func (messages *settleMessages) SetMirror(ctx context.Context, _ int64, mirror string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	messages.mirrored = mirror == store.MirrorMirrored
	return nil
}

func (messages *settleMessages) ResolveSend(ctx context.Context, _, _ int64, _ string, _ int64) (bool, error) {
	return false, ctx.Err()
}

func (messages *settleMessages) ResolveResends(ctx context.Context, _, _ int64, _ string) (int, error) {
	return 0, ctx.Err()
}

func (messages *settleMessages) PutRef(ctx context.Context, ref *store.SurfaceRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	messages.ref = ref.TGMessageID
	return nil
}

func (messages *settleMessages) SetSendResult(ctx context.Context, _, _ int64, sendErr string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	messages.sendErr = sendErr
	return nil
}

// landThenStop answers every sendMessage as Telegram does when the message
// landed, and stops the bot as it does: a detach or swap arriving with the
// response.
type landThenStop struct{ stop context.CancelFunc }

func (answer landThenStop) RoundTrip(*http.Request) (*http.Response, error) {
	answer.stop()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":55}}`)),
	}, nil
}

// A message that landed as its bot stopped is recorded as landed. Blaming
// the stop would be false, and the operator's retry would post it twice.
func TestASendThatLandsAsItsBotStopsIsSent(t *testing.T) {
	botCtx, stop := context.WithCancel(context.Background())
	defer stop()
	client := NewClientAt("http://telegram.invalid", "synthetic-token")
	client.http = &http.Client{Transport: landThenStop{stop: stop}}
	bot := &poller{loopID: "l1", name: "alpha", client: client}
	msgs := &settleMessages{}
	br := withLedger(&Bridge{
		ctx:   context.Background(), // the hub is running
		store: settleStore{msgs: msgs},
		log:   slog.Default(),
		bus:   bus.New(),
	})

	br.deliver(botCtx, bot, sendReq{chatID: 42, text: "landed", recordFor: 7})

	if !msgs.mirrored || msgs.ref != 55 || msgs.sendErr != "" {
		t.Fatalf("settled as mirrored=%v ref=%d err=%q, want mirrored with ref 55 and no failure",
			msgs.mirrored, msgs.ref, msgs.sendErr)
	}
}

// settleStore serves settleMessages. Every other store method panics via
// the embedded nil interface.
type settleStore struct {
	store.Store
	msgs *settleMessages
}

func (fake settleStore) Messages() store.MessageStore { return fake.msgs }

// A bridge that was never started has nothing to settle, and its Stop
// returns without waiting for a deadline.
func TestStopBeforeStartReturns(t *testing.T) {
	br := &Bridge{log: slog.Default(), pollers: map[string]*poller{}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	br.Stop(ctx)
	if ctx.Err() != nil {
		t.Fatal("Stop on a bridge never started waited for its deadline")
	}
}

// A restricted member is in the chat only when Telegram says so.
func TestInChat(t *testing.T) {
	for member, want := range map[ChatMember]bool{
		{Status: "creator"}:                        true,
		{Status: "administrator"}:                  true,
		{Status: "member"}:                         true,
		{Status: "restricted", IsMember: true}:     true,
		{Status: "restricted"}:                     false,
		{Status: "left"}:                           false,
		{Status: "kicked"}:                         false,
		{Status: "a status Telegram adds one day"}: false,
	} {
		if got := inChat(member); got != want {
			t.Errorf("inChat(%+v) = %v, want %v", member, got, want)
		}
	}
}

// A gateway's 502 or 504 and a call left unanswered may each have been
// made; any other refusal, or a call that never reached Telegram, was not
// (#1584, #800).
func TestAttemptMayHaveLanded(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unanswered", &unansweredError{err: errors.New("read: connection reset")}, true},
		{"bad gateway", &APIError{Code: http.StatusBadGateway, Desc: "Bad Gateway"}, true},
		{"gateway timeout", &APIError{Code: http.StatusGatewayTimeout, Desc: "Gateway Timeout"}, true},
		{"wrapped bad gateway", fmt.Errorf("part 2 of 3: %w", &APIError{Code: http.StatusBadGateway}), true},
		{"internal error", &APIError{Code: http.StatusInternalServerError}, false},
		{"rate limited", &APIError{Code: http.StatusTooManyRequests, RetryAfter: 3}, false},
		{"refused", &APIError{Code: http.StatusBadRequest, Desc: "Bad Request: chat not found"}, false},
		{"never sent", errors.New("dial tcp: connection refused"), false},
	}
	for _, tc := range cases {
		if got := attemptMayHaveLanded(tc.err); got != tc.want {
			t.Errorf("%s: attemptMayHaveLanded = %v, want %v", tc.name, got, tc.want)
		}
	}
}
