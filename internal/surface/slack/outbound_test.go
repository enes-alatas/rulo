package slack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/route"
	"github.com/enes-alatas/rulo/internal/store"
)

// A loop's text goes out as mrkdwn: Slack's three markup characters are
// escaped, so a loop cannot post markup by accident, and an @ naming a
// loop's app or an allowed sender becomes the mention Slack notifies on.
func TestSlackText(t *testing.T) {
	adapter, _, _ := inboundFixture(t)
	cases := []struct{ in, want string }{
		{"@milo status?", "<@U0milo> status?"},
		{"thanks @Alice.", "thanks <@U0ALICE>."},
		{"cc @nobody and @all", "cc @nobody and @all"},
		{"a <b> && c", "a &lt;b&gt; &amp;&amp; c"},
		{"<@U0milo> is not a mention a loop writes", "&lt;@U0milo&gt; is not a mention a loop writes"},
		{"mail me@example.com", "mail me@example.com"},
	}
	for _, testCase := range cases {
		if got := adapter.slackText(context.Background(), testCase.in); got != testCase.want {
			t.Errorf("slackText(%q) = %q, want %q", testCase.in, got, testCase.want)
		}
	}
}

// A long message is split where Slack takes it whole: at a line break when
// one is near, and never inside a character.
func TestSplit(t *testing.T) {
	if got := split("short", 10); len(got) != 1 || got[0] != "short" {
		t.Fatalf("split(short) = %q", got)
	}
	lines := split("aaaaaaa\nbbbbbbb\nccc", 10)
	if strings.Join(lines, "|") != "aaaaaaa|bbbbbbb|ccc" {
		t.Errorf("split at line breaks = %q", lines)
	}
	text := strings.Repeat("ç", 20) // two bytes each, no line breaks
	var joined string
	for _, piece := range split(text, 7) {
		if len(piece) > 7 || !utf8.ValidString(piece) {
			t.Fatalf("piece %q is over the limit or cut inside a character", piece)
		}
		joined += piece
	}
	if joined != text {
		t.Errorf("pieces rejoin to %q, want the text back", joined)
	}
}

// A loop's reply goes in the thread of what it answers when that is on
// Slack in the same channel: under the thread's first message, since a
// Slack thread is one level deep. Anything else gets the quoted line.
func TestRenderThreadsAReply(t *testing.T) {
	adapter, db, _ := inboundFixture(t)
	ctx := context.Background()
	insert := func(msg *store.Message) *store.Message {
		t.Helper()
		msg.Conversation, msg.Channel = store.ConversationGroup, "fleet"
		if err := db.Messages().Insert(ctx, msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	root := insert(&store.Message{Origin: store.OriginSlackChannel, Author: "alice", Text: "who has the deploy?",
		SlackChannelID: "C0FLEET", SlackTS: "1.1"})
	inThread := insert(&store.Message{Origin: store.OriginSlackChannel, Author: "bob", Text: "not me",
		SlackChannelID: "C0FLEET", SlackTS: "1.2", ReplyToID: root.ID})
	fromWeb := insert(&store.Message{Origin: store.OriginWeb, Author: "enes", Text: "and the release notes?"})

	cases := []struct {
		name       string
		replyTo    int64
		channel    string
		wantThread string
		wantQuote  bool
	}{
		{"a channel message", root.ID, "C0FLEET", "1.1", false},
		{"a reply in its thread", inThread.ID, "C0FLEET", "1.1", false},
		{"a message in another channel", root.ID, "D0OWNER", "", true},
		{"a message not on Slack", fromWeb.ID, "C0FLEET", "", true},
	}
	for _, testCase := range cases {
		mp := &route.MessagePayload{Message: store.Message{Origin: store.OriginLoop, FromLoopID: "loop_terra",
			Text: "on it", ReplyToID: testCase.replyTo}}
		thread, text := adapter.render(ctx, mp, testCase.channel)
		if thread != testCase.wantThread {
			t.Errorf("%s: thread %q, want %q", testCase.name, thread, testCase.wantThread)
		}
		if quoted := strings.HasPrefix(text, "↳ re "); quoted != testCase.wantQuote || !strings.HasSuffix(text, "on it") {
			t.Errorf("%s: text %q, quoted %v, want quoted %v", testCase.name, text, quoted, testCase.wantQuote)
		}
	}
}

// landThenStop answers every post as Slack does when the message landed,
// and stops the app as it does: a detach or swap arriving with the
// response.
type landThenStop struct{ stop context.CancelFunc }

func (answer landThenStop) RoundTrip(*http.Request) (*http.Response, error) {
	answer.stop()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true,"ts":"9.9"}`)),
	}, nil
}

// A message that landed as its app stopped is recorded as landed. Blaming
// the stop would be false, and the operator's retry would post it twice.
func TestASendThatLandsAsItsAppStopsIsSent(t *testing.T) {
	adapter, db, _ := inboundFixture(t)
	ctx := context.Background()
	adapter.ctx = ctx // the hub is running
	linkCtx, stop := context.WithCancel(ctx)
	defer stop()
	adapter.client.http = &http.Client{Transport: landThenStop{stop: stop}}
	if _, err := db.Rooms().Bind(ctx, "loop_terra", store.SurfaceSlack, "C0FLEET", "fleet", 1); err != nil {
		t.Fatal(err)
	}
	msg := &store.Message{Origin: store.OriginLoop, FromLoopID: "loop_terra", Conversation: store.ConversationGroup, Channel: "fleet",
		Text: "landed", Mirror: store.MirrorPending}
	if err := db.Messages().Insert(ctx, msg); err != nil {
		t.Fatal(err)
	}

	adapter.send(linkCtx, &route.MessagePayload{Message: *msg})

	got, err := db.Messages().Get(ctx, msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mirror != store.MirrorMirrored || got.SlackTS != "9.9" || got.SendError != "" {
		t.Fatalf("settled as mirror=%q ts=%q err=%q, want mirrored at 9.9 with no failure",
			got.Mirror, got.SlackTS, got.SendError)
	}
}

// An adapter that was never started has nothing to settle, and its Stop
// returns without waiting for a deadline.
func TestStopBeforeStartReturns(t *testing.T) {
	adapter := New(nil, nil, nil, nil, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	adapter.Stop(ctx)
	if ctx.Err() != nil {
		t.Fatal("Stop on an adapter never started waited for its deadline")
	}
}

// failingPosts answers every Web API call with the one way it is set to
// fail, counting the chat.postMessage calls it was handed.
type failingPosts struct {
	status int // an HTTP status to answer with; 0 for err instead
	err    error
	body   string
	posts  *int
}

func (answer failingPosts) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/chat.postMessage") {
		*answer.posts++
	}
	if answer.status == 0 {
		return nil, answer.err
	}
	return &http.Response{
		StatusCode: answer.status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(answer.body)),
	}, nil
}

// A notice of the hub's own is posted at most once, whatever Slack answers:
// a 502 or 504 from its edge, or no answer at all, can come back for a post
// Slack made, and a copy of a notice reads to its owner as the thing
// happening again. Only a loop's own words are retried (#1585, as #1584
// for Telegram).
func TestANoticeIsPostedAtMostOnce(t *testing.T) {
	answers := map[string]failingPosts{
		"502":           {status: http.StatusBadGateway},
		"504":           {status: http.StatusGatewayTimeout},
		"unanswered":    {err: errors.New("net/http: timeout awaiting response headers")},
		"internalError": {status: http.StatusOK, body: `{"ok":false,"error":"internal_error"}`},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			adapter, _, _ := inboundFixture(t)
			posts := 0
			answer.posts = &posts
			adapter.client.http = &http.Client{Transport: answer}
			adapter.postNotice(context.Background(), "loop_terra", notice{channel: "D0OWNER", text: "Spool: terra's workstation is up again."})
			if posts != 1 {
				t.Fatalf("the notice was posted %d times, want once", posts)
			}
		})
	}
}
