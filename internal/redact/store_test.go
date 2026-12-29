package redact

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// The doubles below implement only the methods these tests drive; the
// embedded interface supplies the rest and panics if anything calls one,
// which is the right answer for a decorator test that reached too far.
type recordingTurns struct {
	store.TurnStore
	got *store.Turn
}

func (recorder *recordingTurns) Create(_ context.Context, turn *store.Turn) error {
	recorder.got = turn
	return nil
}

func (recorder *recordingTurns) Finish(_ context.Context, turn *store.Turn) error {
	recorder.got = turn
	return nil
}

type recordingEvents struct {
	store.EventStore
	got    *store.Event
	stored string
}

func (recorder *recordingEvents) Insert(_ context.Context, event *store.Event) (int64, error) {
	recorder.got = event
	return 7, nil
}

// Rewrite stands for one stored payload, recording what is written back.
func (recorder *recordingEvents) Rewrite(_ context.Context, _ int64, clean func(string) string) (int, error) {
	recorder.got = &store.Event{Payload: clean(recorder.stored)}
	return 1, nil
}

type recordingMessages struct {
	store.MessageStore
	got     *store.Message
	sendErr string
}

func (recorder *recordingMessages) Insert(_ context.Context, message *store.Message) error {
	recorder.got = message
	message.ID = 42 // the sqlite store fills the new row's id in; so must the double
	return nil
}

func (recorder *recordingMessages) SetSendResult(_ context.Context, _, _ int64, sendErr string) error {
	recorder.sendErr = sendErr
	return nil
}

func (recorder *recordingMessages) FailInterruptedSends(_ context.Context, _ int64, sendErr string) ([]*store.Message, error) {
	recorder.sendErr = sendErr
	return nil, nil
}

type recordingLoops struct {
	store.LoopStore
	note    string
	refusal string
	doing   string
	check   *store.CloudCheck
}

func (recorder *recordingLoops) SetCloudCheck(_ context.Context, _ string, check *store.CloudCheck) error {
	recorder.check = check
	return nil
}

func (recorder *recordingLoops) SetDoing(_ context.Context, _, doing string, _ int64) (bool, error) {
	recorder.doing = doing
	return true, nil
}

func (recorder *recordingLoops) SetModelRefusal(_ context.Context, _, _, refusal string, _ int64) error {
	recorder.refusal = refusal
	return nil
}

func (recorder *recordingLoops) SetRotation(_ context.Context, _ string, _ bool, _, note string) error {
	recorder.note = note
	return nil
}

type fakeStore struct {
	store.Store
	loops    store.LoopStore
	turns    store.TurnStore
	events   store.EventStore
	messages store.MessageStore
}

func (fake fakeStore) Loops() store.LoopStore       { return fake.loops }
func (fake fakeStore) Turns() store.TurnStore       { return fake.turns }
func (fake fakeStore) Events() store.EventStore     { return fake.events }
func (fake fakeStore) Messages() store.MessageStore { return fake.messages }

const secretValue = "ghp_storedsecretvalue"

type doubles struct {
	loops    *recordingLoops
	turns    *recordingTurns
	events   *recordingEvents
	messages *recordingMessages
}

func decorated(t *testing.T) (store.Store, doubles) {
	t.Helper()
	return decoratedWith(t, Secret{Name: "GH_TOKEN", Value: secretValue})
}

func decoratedWith(t *testing.T, secrets ...Secret) (store.Store, doubles) {
	t.Helper()
	redactor, _ := loaded(t, secrets...)
	recorders := doubles{&recordingLoops{}, &recordingTurns{}, &recordingEvents{}, &recordingMessages{}}
	inner := fakeStore{loops: recorders.loops, turns: recorders.turns, events: recorders.events, messages: recorders.messages}
	return Store(inner, redactor), recorders
}

func TestTurnTextIsRedactedOnTheWayIn(t *testing.T) {
	redacting, recorders := decorated(t)

	for _, write := range []struct {
		name string
		call func(*store.Turn) error
	}{
		{"Create", func(turn *store.Turn) error { return redacting.Turns().Create(context.Background(), turn) }},
		{"Finish", func(turn *store.Turn) error { return redacting.Turns().Finish(context.Background(), turn) }},
	} {
		if err := write.call(&store.Turn{ResultText: "here is " + secretValue}); err != nil {
			t.Fatalf("%s: %v", write.name, err)
		}
		if got := recorders.turns.got.ResultText; got != "here is <redacted:GH_TOKEN>" {
			t.Errorf("%s stored %q", write.name, got)
		}
	}
}

// A model refusal is the refused turn's result text, stored on the loop.
func TestModelRefusalIsRedacted(t *testing.T) {
	redacting, recorders := decorated(t)

	if err := redacting.Loops().SetModelRefusal(context.Background(), "loop", "m", "no model named "+secretValue, 1); err != nil {
		t.Fatalf("SetModelRefusal: %v", err)
	}
	if want := "no model named <redacted:GH_TOKEN>"; recorders.loops.refusal != want {
		t.Errorf("stored refusal %q", recorders.loops.refusal)
	}
}

// A failed setup check's detail quotes the CLI's last line (#1182).
func TestCloudCheckDetailIsRedacted(t *testing.T) {
	redacting, recorders := decorated(t)

	check := &store.CloudCheck{State: store.CloudCheckFailed, Stage: "environment", Detail: "the CLI said " + secretValue}
	if err := redacting.Loops().SetCloudCheck(context.Background(), "loop", check); err != nil {
		t.Fatalf("SetCloudCheck: %v", err)
	}
	if want := "the CLI said <redacted:GH_TOKEN>"; recorders.loops.check == nil || recorders.loops.check.Detail != want {
		t.Errorf("stored check %+v", recorders.loops.check)
	}
	if check.Detail != "the CLI said "+secretValue {
		t.Error("the decorator changed the caller's check")
	}
	if err := redacting.Loops().SetCloudCheck(context.Background(), "loop", nil); err != nil || recorders.loops.check != nil {
		t.Errorf("a nil check: %v, stored %+v", err, recorders.loops.check)
	}
}

// A doing is the loop's own words from its status note, stored on the loop
// (#751). The store cuts it to MaxDoing characters, so the decorator must see
// it uncut: a secret the cut would split no longer matches whole, and its
// first part would be stored in the clear.
func TestDoingIsRedacted(t *testing.T) {
	redacting, recorders := decorated(t)

	if _, err := redacting.Loops().SetDoing(context.Background(), "loop", "testing with "+secretValue, 1); err != nil {
		t.Fatalf("SetDoing: %v", err)
	}
	if want := "testing with <redacted:GH_TOKEN>"; recorders.loops.doing != want {
		t.Errorf("stored doing %q", recorders.loops.doing)
	}

	longSecret := "ghp_" + strings.Repeat("s", store.MaxDoing+20)
	redacting, recorders = decoratedWith(t, Secret{Name: "LONG_TOKEN", Value: longSecret})
	prefix := strings.Repeat("p", store.MaxDoing-20)
	if _, err := redacting.Loops().SetDoing(context.Background(), "loop", prefix+longSecret, 1); err != nil {
		t.Fatalf("SetDoing: %v", err)
	}
	if want := prefix + "<redacted:LONG_TOKEN>"; recorders.loops.doing != want {
		t.Errorf("stored doing %q, want %q", recorders.loops.doing, want)
	}
}

// The raw claude event is where a tool input lands, which is how a secret
// passed to a command ends up in the transcript.
func TestEventPayloadIsRedactedOnTheWayIn(t *testing.T) {
	redacting, recorders := decorated(t)

	id, err := redacting.Events().Insert(context.Background(), &store.Event{
		Payload: `{"type":"tool_use","input":{"env":"` + secretValue + `"}}`,
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if id != 7 {
		t.Errorf("Insert returned id %d, want the inner store's 7", id)
	}
	if got := recorders.events.got.Payload; got != `{"type":"tool_use","input":{"env":"<redacted:GH_TOKEN>"}}` {
		t.Errorf("stored payload %q", got)
	}
}

type recordingAttachments struct {
	store.AttachmentStore
	got *store.Attachment
}

func (recorder *recordingAttachments) Insert(_ context.Context, attachment *store.Attachment) error {
	recorder.got = attachment
	attachment.ID = 9
	return nil
}

type attachmentStore struct {
	store.Store
	attachments store.AttachmentStore
}

func (fake attachmentStore) Attachments() store.AttachmentStore { return fake.attachments }

// An attachment's name is the sender's to choose, so it is free text.
func TestAttachmentNameIsRedacted(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "GH_TOKEN", Value: secretValue})
	recorder := &recordingAttachments{}
	redacting := Store(attachmentStore{attachments: recorder}, redactor)
	attachment := &store.Attachment{Name: secretValue + ".txt"}
	if err := redacting.Attachments().Insert(context.Background(), attachment); err != nil {
		t.Fatal(err)
	}
	if recorder.got.Name != "<redacted:GH_TOKEN>.txt" || attachment.ID != 9 {
		t.Errorf("stored %+v", recorder.got)
	}
}

type recordingPolls struct {
	store.PollStore
	got *store.Poll
}

func (recorder *recordingPolls) Create(_ context.Context, poll *store.Poll) error {
	recorder.got = poll
	return nil
}

type recordingEgressRequests struct {
	store.EgressRequestStore
	reason, changed, note string
}

func (recorder *recordingEgressRequests) Change(_ context.Context, _ string, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	recorder.changed = ask.Reason
	return nil, nil
}

func (recorder *recordingEgressRequests) Ask(_ context.Context, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	recorder.reason = ask.Reason
	return nil, nil
}

func (recorder *recordingEgressRequests) Reject(_ context.Context, _ string, decision store.EgressDecision) error {
	recorder.note = decision.Note
	return nil
}

type egressRequestStore struct {
	store.Store
	requests store.EgressRequestStore
}

func (fake egressRequestStore) EgressRequests() store.EgressRequestStore { return fake.requests }

// A loop's reason for a host and an admin's note back are free text, stored
// and later shown to people and loops (#2043).
func TestEgressRequestWordsAreRedacted(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "GH_TOKEN", Value: secretValue})
	recorder := &recordingEgressRequests{}
	redacting := Store(egressRequestStore{requests: recorder}, redactor).EgressRequests()
	if _, err := redacting.Ask(context.Background(), store.EgressAsk{Reason: "needs " + secretValue}); err != nil {
		t.Fatal(err)
	}
	if _, err := redacting.Change(context.Background(), "egress_x", store.EgressAsk{Reason: "still needs " + secretValue}); err != nil {
		t.Fatal(err)
	}
	if err := redacting.Reject(context.Background(), "egress_x", store.EgressDecision{Note: "not with " + secretValue}); err != nil {
		t.Fatal(err)
	}
	if recorder.reason != "needs <redacted:GH_TOKEN>" || recorder.changed != "still needs <redacted:GH_TOKEN>" || recorder.note != "not with <redacted:GH_TOKEN>" {
		t.Errorf("stored reason %q, changed to %q, and note %q", recorder.reason, recorder.changed, recorder.note)
	}
}

type pollStore struct {
	store.Store
	polls store.PollStore
}

func (fake pollStore) Polls() store.PollStore { return fake.polls }

// A poll's options are the polling loop's words, so they are free text.
func TestPollOptionsAreRedacted(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "GH_TOKEN", Value: secretValue})
	recorder := &recordingPolls{}
	redacting := Store(pollStore{polls: recorder}, redactor)
	poll := &store.Poll{Options: []string{"keep", "use " + secretValue}}
	if err := redacting.Polls().Create(context.Background(), poll); err != nil {
		t.Fatal(err)
	}
	if got := recorder.got.Options; got[0] != "keep" || got[1] != "use <redacted:GH_TOKEN>" {
		t.Errorf("stored options %q", got)
	}
}

func TestMessageTextIsRedactedAndTheNewIDStillComesBack(t *testing.T) {
	redacting, recorders := decorated(t)

	message := &store.Message{Text: "the token is " + secretValue}
	if err := redacting.Messages().Insert(context.Background(), message); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if got := recorders.messages.got.Text; got != "the token is <redacted:GH_TOKEN>" {
		t.Errorf("stored text %q", got)
	}
	// Redacting a copy would drop this, and the router routes by it.
	if message.ID != 42 {
		t.Errorf("caller's message id = %d, want the id the store assigned", message.ID)
	}
}

// #146 itself: the transport error that quoted the URL it failed on.
func TestSendErrorIsRedacted(t *testing.T) {
	redacting, recorders := decorated(t)

	err := redacting.Messages().SetSendResult(context.Background(), 1, 99,
		`Post "https://api.telegram.org/bot`+secretValue+`/send": timeout`)
	if err != nil {
		t.Fatalf("SetSendResult: %v", err)
	}
	if want := `Post "https://api.telegram.org/bot<redacted:GH_TOKEN>/send": timeout`; recorders.messages.sendErr != want {
		t.Errorf("stored send error %q", recorders.messages.sendErr)
	}
}

// The restart sweep stores its reason in the same column as a transport
// error, so it goes through the same redaction.
func TestInterruptedSendErrorIsRedacted(t *testing.T) {
	redacting, recorders := decorated(t)

	if _, err := redacting.Messages().FailInterruptedSends(context.Background(), 99,
		"restarted mid-send to bot"+secretValue); err != nil {
		t.Fatalf("FailInterruptedSends: %v", err)
	}
	if want := "restarted mid-send to bot<redacted:GH_TOKEN>"; recorders.messages.sendErr != want {
		t.Errorf("stored send error %q", recorders.messages.sendErr)
	}
}

// TestEveryStoreWriteIsClassified walks every sub-interface of the Store
// seam — all twelve, not just the decorated three — and requires each method
// to be listed with whether it writes free text a secret could be in.
//
// The walk is this wide because the narrow version lied. It covered the three
// interfaces the decorator happened to wrap, so a free-text write added
// anywhere else compiled and passed in silence; LoopStore.SetRotation, which
// stores a loop's handoff note, was already such a write when this test first
// claimed the seam was covered.
//
// A true here means the decorator redacts it and a test above proves it. A
// false is a claim that the method writes nothing a secret can hide in, or
// that redacting it would break what it is for — the comments below say
// which, for the ones where it is not obvious.
func TestEveryStoreWriteIsClassified(t *testing.T) {
	classified := map[string]map[string]bool{
		"LoopStore": {
			"SetRotation":     true, // the loop's own handoff note
			"SetModelRefusal": true, // the refused turn's result text
			"SetDoing":        true, // the loop's own words, from its status note
			// Create and Edit carry the surface and hub-MCP tokens themselves.
			// Redacting those would write a placeholder where the
			// credential belongs; the mission is operator-written text, and
			// an operator pasting their own secret into it is #30's problem.
			"Create": false, "Edit": false,
			"Delete": false, "Get": false, "GetByHubMCPToken": false,
			"GetByName": false, "List": false,
			"SetOwnerUser": false, "DropClaims": false, "OwnerReaches": false, "SetOwnerDMChat": false, "SetPromptHash": false,
			"SetRuntime": false, "SetWorkstationOff": false,
			// counts, and a store.BackgroundEnded* value, never text
			"SetBackground": false,
			// the pauser is a user's name, "operator" or a token's actor, never text
			"Pause": false, "Resume": false,
			// mints the hub token itself, which is the secret, from no text
			"RotateHubMCPToken": false,
			"RevokeHubMCPToken": false,
			// a digest and a time; a check's detail quotes the CLI
			"ConfirmCloudAllowlist": false, "SetCloudCheck": true, "SetCloudScriptDigest": false,
			// a fixed path and the workstation's size
			"Rehome": false,
			// Slack ids and a timestamp, the counterparts of the two
			// Telegram setters above.
			"SetSlackOwnerDM": false,
		},
		"TurnStore": {
			"Create": true, "Finish": true,
			"ListByLoop": false, "Latest": false, "LastCompleted": false, "InterruptDangling": false,
			"CostSince": false, "SessionCost": false,
		},
		"EventStore": {
			"Insert":     true,
			"Rewrite":    true,
			"ListByLoop": false, "ListByLoopBefore": false, "DeleteBefore": false,
		},
		"MessageStore": {
			"Insert": true, "SetSendResult": true, "FailInterruptedSends": true,
			// SetMirror writes one of three constants, never text.
			"SetMirror":    false,
			"SetDelivered": false, "MarkDropped": false, "Traffic": false, "List": false, "ListConversation": false, "ListDM": false,
			"ListPrivateThreads": false, "ListChannel": false,
			"Get": false, "SendFailuresToTell": false, "UnresolvedSendFailures": false,
			"Undelivered": false,
			// ResolveSend and ResolveResends write timestamps and ids,
			// never text.
			"ResolveSend": false, "ResolveResends": false,
			"MarkSendFailuresTold":    false,
			"AcknowledgeSendFailures": false,
			"PutRef":                  false, "Ref": false, "Refs": false, "RecordSighting": false, "ByRef": false,
			"ByTGKey": false, "LatestGroupPostBy": false, "BySlackTS": false,
			// a channel id and a ts, both Slack's
			"SetSlackRef": false,
			// an edit's time on the message it edits, and on a deletion
			// a blank where its words were; the correction's words are
			// an Insert
			"MarkEdited": false,
			// A reply target is a message id, read or written; never text.
			"SightedReplyTarget": false, "AdoptReplyTarget": false,
		},
		"AttachmentStore": {
			"Insert": true,
			// Expire writes a timestamp; the reads return rows as stored.
			"Expire": false, "Get": false, "ByMessage": false,
			// RemoveByMessage is Expire for one deleted message.
			"RemoveByMessage": false,
			// Claim writes a message id and ExpireUnsent a timestamp; the
			// name was redacted when the upload was inserted.
			"ByMessages": false, "Claim": false, "ExpireUnsent": false,
			// RemoveUnsent is ExpireUnsent for one upload.
			"RemoveUnsent": false,
		},
		"InboxStore": {
			// Push queues an envelope the loop is about to be handed. Its
			// text came from a message that was redacted at Insert, and this
			// copy is delivery input as much as a record: redacting here
			// would edit what the loop is told, not just what is kept.
			"Push": false, "Drain": false, "Waiting": false,
		},
		"SettingsStore": {
			// Holds the operator's Claude token. Redacting a secret on its
			// way into the table it is read back out of is a circle.
			"Set": false, "Get": false,
		},
		"ClaudeLoginStore": {
			// A Claude login's sign-in, which the redactor reads its tokens
			// from: redacting it on the way in is a circle, as for settings.
			// The rest is a name, a user id, times, a check's outcome,
			// plan usage and a Resume now hold (ADR-0060).
			"Create": false, "SetAccount": false, "SetCheck": false, "SetPlanUsage": false,
			"SetPlanCapResumedUntil": false, "Delete": false, "Get": false, "List": false,
		},
		"ConnectionStore": {
			// A connection's secret, the loops' tool secrets among them,
			// same reason; its config is operator-written, like a rule, and
			// read back in full.
			"Create": false, "SetSecret": false, "Delete": false, "Get": false, "List": false,
			// Names, loop ids and a timestamp.
			"Attach": false, "Detach": false, "ListByLoop": false, "Share": false, "Revoke": false,
			"AttachTeam": false, "DetachTeam": false,
			// A check's status, reason code and time: the hub's own words,
			// never the server's (#1360).
			"SetLastCheck": false,
			// The record: actions, names and timestamps, never a value.
			"Events": false,
			// Retired values, read for the redactor alone, as List is.
			"Retired": false,
		},
		"FleetRuleStore": {
			// Operator-written rule text, rendered into every prompt.
			"Create": false, "Update": false,
			"Delete": false, "Get": false, "List": false,
		},
		"ChannelStore": {
			// A channel's description is operator-written text for the
			// loops in it to read, like a rule; the rest are names, ids and
			// timestamps.
			"Create": false, "SetDescription": false, "Delete": false,
			"AddLoop": false, "RemoveLoop": false, "Get": false, "List": false,
			"SetTeam": false,
			// A channel's chat is a surface, a chat id, the chat's title as
			// the surface reports it, timestamps and who bound it, as the
			// audit names a user (ADR-0070).
			"Chat": false, "BindChat": false, "MoveChat": false, "UnbindChat": false,
			"BindMember": false, "FoundChats": false,
		},
		"TeamStore": {
			// A team's description is operator-written text, like a
			// channel's; the rest are names and timestamps.
			"Create": false, "CreateFromChannel": false, "Edit": false, "Delete": false, "Get": false, "List": false,
			// the order holds team names, which are under the loop-name rule
			"Order": false, "SetOrder": false,
		},
		"ProblemStore": {
			// A symptom from a fixed set, ids, timestamps and who cleared it.
			"Open": false, "Clear": false, "ListOpen": false,
		},
		"ReactionStore": {
			// Ids, timestamps, a reactor's display name as the surface
			// reports it, and an emoji. A loop's emoji is one the hub
			// accepted as an emoji and nothing else (route.SendReaction),
			// so it cannot carry text.
			"Add": false, "Remove": false, "ListByMessages": false, "Untold": false, "MarkTold": false, "Seen": false,
		},
		"PollStore": {
			// A ballot's options are the polling loop's words.
			"Create": true,
			// A vote is option indexes, a voter's display name as the
			// surface reports it, and ids; a close is a timestamp.
			"Vote": false, "Close": false, "MarkVotesTold": false, "MarkClosesTold": false,
			"Get": false, "ListByMessages": false, "Votes": false, "Due": false,
			"UntoldVotes": false, "UntoldCloses": false,
			// Telegram's id for a poll, never text.
			"SetTGPollID": false, "ByTGPollID": false,
		},
		"RoomStore": {
			// Ids, channel names and timestamps, and a chat's title as the
			// surface reports it: a name people chose for a room, written
			// by no loop.
			"Sight": false, "Bind": false, "BindTogether": false, "Forget": false, "Move": false, "List": false, "ListByRoom": false,
		},
		"SessionStore": {
			"Create": false, "Get": false, "End": false, "EndDangling": false, "ListByLoop": false,
		},
		"ScheduleStore": {
			"Set": false, "SetFixed": false, "SetLastTick": false, "Get": false, "All": false, "Delete": false,
		},
		"TGSenderStore": {
			"Create": false, "SetStatus": false, "Delete": false, "Get": false, "List": false,
		},
		"SlackSenderStore": {
			"Create": false, "SetStatus": false, "Delete": false, "Get": false, "List": false,
		},
		"ModelStore": {
			// A resolution is a model id the CLI reported at init. A custom
			// entry is an operator-typed model id and label, like a rule.
			"SetResolution": false, "AddCustom": false, "SetCustomLabel": false,
			"DeleteCustom": false, "Resolutions": false, "ListCustom": false,
		},
		"UserStore": {
			// A user's name and role, and a password kept as a one-way
			// hash, which redacting would make unverifiable; no loop's
			// output reaches any of it (ADR-0048).
			"Create": false, "SetPassword": false, "SetRole": false,
			"Delete": false, "Get": false, "GetByName": false, "List": false,
		},
		"LoopChangeStore": {
			// A user's name, a route's action, a loop's id and name, and a
			// time; the API takes all of it, and no loop's output reaches
			// it (ADR-0048).
			"Record": false, "List": false,
		},
		"PrivateChatStore": {
			// A loop id, a sender's surface id and a chat id or DM channel,
			// all read off the surface's own message (ADR-0049).
			"Capture": false, "Get": false, "List": false,
		},
		"UserLinkStore": {
			// A user id, a sender's surface id, times, and a link code's
			// SHA-256; the code itself is never kept (#703).
			"SetCode": false, "List": false, "Delete": false, "Waiting": false, "Changes": false,
			// Reads only: persons and the names of the users they are linked to.
			"LinkedUsers": false,
			// A person's surface id and the name their surface gives them, as a
			// sender row keeps them, a user and loop id or name, and times
			// (ADR-0051); a stranger's text is never kept.
			"Claim": false, "Confirm": false,
		},
		"UserSessionStore": {
			// The SHA-256 of a session ID and of the token a token session
			// was opened with, a user id and times.
			"Create": false, "Get": false, "Touch": false,
			"Delete": false, "DeleteForUser": false, "DeleteExpired": false,
		},
		"SignInThrottleStore": {
			// A name tried at sign-in, a count and times; the API takes
			// the name, and no loop's output reaches it.
			"Fail": false, "Lock": false, "Clear": false,
			"Get": false, "DeleteBefore": false,
		},
		"ManagementTokenStore": {
			// A token's name under the loop-name rule, a user id, times
			// and the token's SHA-256; the value itself is never stored,
			// and no loop's output reaches any of it (ADR-0067).
			"Mint": false, "List": false, "Get": false, "GetByToken": false,
			"Touch": false, "Delete": false,
		},
		"EgressRequestStore": {
			// Why the loop wants the host, in its own words, and an
			// admin's note back to it (#2043). The host itself is held to a
			// host name's characters before it gets here.
			"Ask": true, "Change": true, "Reject": true,
			// Ids, list names, user names and times.
			"Allow": false, "Reopen": false, "Cover": false, "Unlist": false,
			"Get": false, "List": false, "Sources": false,
			"Untold": false, "MarkTold": false,
		},
	}

	seam := reflect.TypeOf((*store.Store)(nil)).Elem()
	seen := map[string]bool{}
	for i := range seam.NumMethod() {
		out := seam.Method(i).Type.Out(0)
		if out.Kind() != reflect.Interface || !strings.HasSuffix(out.Name(), "Store") {
			continue // Close() error, and anything else that is not a sub-store
		}
		seen[out.Name()] = true
		listed, ok := classified[out.Name()]
		if !ok {
			t.Errorf("%s is a new sub-store: classify its methods here", out.Name())
			continue
		}
		for j := range out.NumMethod() {
			method := out.Method(j).Name
			if _, known := listed[method]; !known {
				t.Errorf("%s.%s is new: classify it here — does it write text a secret could be in? If so, redact it in store.go and test it above.",
					out.Name(), method)
			}
		}
		if out.NumMethod() != len(listed) {
			t.Errorf("%s has %d methods but %d are listed: one was removed, or one is listed twice",
				out.Name(), out.NumMethod(), len(listed))
		}
	}
	for name := range classified {
		if !seen[name] {
			t.Errorf("%s is listed here but is no longer part of the Store seam", name)
		}
	}
}

// A rewrite of stored events can only mask more: a held secret the caller's
// clean leaves in, or puts back, is redacted before it is written.
func TestEventRewriteIsRedactedOnTheWayIn(t *testing.T) {
	redacting, recorders := decorated(t)
	recorders.events.stored = `{"input":"` + secretValue + ` and carried"}`
	if _, err := redacting.Events().Rewrite(context.Background(), 0, func(payload string) string {
		return strings.ReplaceAll(payload, "carried", "<masked>")
	}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if got := recorders.events.got.Payload; got != `{"input":"<redacted:GH_TOKEN> and <masked>"}` {
		t.Errorf("rewritten payload %q", got)
	}
}
