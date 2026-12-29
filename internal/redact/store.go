package redact

import (
	"context"

	"github.com/enes-alatas/rulo/internal/store"
)

// Store wraps inner so that the free text Rulo persists — a turn's result,
// a raw claude event (which carries the assistant's words and every tool
// input), a chat message, a failed send's error — cannot carry a known secret
// value into the database.
//
// It decorates the store rather than the callers because the callers are the
// problem: inserts happen in internal/loop, internal/route and
// internal/surface/telegram, and the next one will happen somewhere else
// again. A decorator wired once in cmd/ covers the sites that do not know it
// exists.
//
// Writes are redacted, reads are not: a row written before this existed stays
// as it is on disk, and the API boundary redacts it on the way out.
//
// Redaction is in place — the caller's struct is edited, not copied. Two
// reasons, and the first is a bug this cost: these writes hand values *back*
// (Messages.Insert fills in the new row's ID), so a decorator that persisted
// a copy would drop that, and would keep dropping whatever the next
// write-back field turns out to be. The second is that the caller usually
// goes on to publish the same struct on the bus, and the copy it published
// would still hold the secret.
func Store(inner store.Store, redactor *Redactor) store.Store {
	return redactedStore{Store: inner, redactor: redactor}
}

type redactedStore struct {
	store.Store
	redactor *Redactor
}

func (redacted redactedStore) Loops() store.LoopStore {
	return loops{redacted.Store.Loops(), redacted.redactor}
}

func (redacted redactedStore) Turns() store.TurnStore {
	return turns{redacted.Store.Turns(), redacted.redactor}
}

func (redacted redactedStore) Events() store.EventStore {
	return events{redacted.Store.Events(), redacted.redactor}
}

func (redacted redactedStore) Messages() store.MessageStore {
	return messages{redacted.Store.Messages(), redacted.redactor}
}

func (redacted redactedStore) Attachments() store.AttachmentStore {
	return attachments{redacted.Store.Attachments(), redacted.redactor}
}

func (redacted redactedStore) Polls() store.PollStore {
	return polls{redacted.Store.Polls(), redacted.redactor}
}

func (redacted redactedStore) EgressRequests() store.EgressRequestStore {
	return egressRequests{redacted.Store.EgressRequests(), redacted.redactor}
}

// egressRequests redacts what a loop says a host is for, and what an admin
// who rejects it writes back.
type egressRequests struct {
	store.EgressRequestStore
	redactor *Redactor
}

func (requestStore egressRequests) Ask(ctx context.Context, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	ask.Reason = requestStore.redactor.Text(ask.Reason)
	return requestStore.EgressRequestStore.Ask(ctx, ask)
}

func (requestStore egressRequests) Change(ctx context.Context, id string, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	ask.Reason = requestStore.redactor.Text(ask.Reason)
	return requestStore.EgressRequestStore.Change(ctx, id, ask)
}

func (requestStore egressRequests) Reject(ctx context.Context, id string, decision store.EgressDecision) error {
	decision.Note = requestStore.redactor.Text(decision.Note)
	return requestStore.EgressRequestStore.Reject(ctx, id, decision)
}

// polls redacts a ballot's options, which the loop that polled wrote. Its
// question is the poll message's text, redacted where the message is.
type polls struct {
	store.PollStore
	redactor *Redactor
}

func (pollStore polls) Create(ctx context.Context, poll *store.Poll) error {
	if poll != nil {
		for i, option := range poll.Options {
			poll.Options[i] = pollStore.redactor.Text(option)
		}
	}
	return pollStore.PollStore.Create(ctx, poll)
}

// attachments redacts the one free-text field an attachment row carries:
// its name, which the sender chose. The file is not text the redactor can
// read, and is never logged.
type attachments struct {
	store.AttachmentStore
	redactor *Redactor
}

func (attachmentStore attachments) Insert(ctx context.Context, attachment *store.Attachment) error {
	if attachment != nil {
		attachment.Name = attachmentStore.redactor.Text(attachment.Name)
	}
	return attachmentStore.AttachmentStore.Insert(ctx, attachment)
}

// loops redacts the one free-text field a loop row carries. Its token fields
// are deliberately untouched: those values *are* the secrets, and a decorator
// that redacted them on the way in would write a placeholder where the bot
// token belongs and take the loop's bot down with it.
type loops struct {
	store.LoopStore
	redactor *Redactor
}

func (loopStore loops) SetRotation(ctx context.Context, id string, pending bool, reason, note string) error {
	// The handoff note is written by the loop, in its own words, and read
	// back into the next session's prompt — free text with a turn's worth of
	// whatever it was holding.
	return loopStore.LoopStore.SetRotation(ctx, id, pending, reason, loopStore.redactor.Text(note))
}

func (loopStore loops) SetModelRefusal(ctx context.Context, id, model, refusal string, updatedAt int64) error {
	// The CLI's sentence around the configured model id. It is the refused
	// turn's result text, which the turn row stores redacted, so the loop
	// row stores the same.
	return loopStore.LoopStore.SetModelRefusal(ctx, id, model, loopStore.redactor.Text(refusal), updatedAt)
}

func (loopStore loops) SetDoing(ctx context.Context, id, doing string, at int64) (bool, error) {
	// The loop's own words, from its status note, which the turn row stores
	// redacted, so the loop row stores the same (#751). It arrives uncut: the
	// store cuts it after this, so a secret longer than store.MaxDoing still
	// matches whole.
	return loopStore.LoopStore.SetDoing(ctx, id, loopStore.redactor.Text(doing), at)
}

func (loopStore loops) SetCloudCheck(ctx context.Context, id string, check *store.CloudCheck) error {
	// A failed check's detail quotes the CLI's last line, what claude.ai
	// answered a start, which the hub can't vouch for (#1182).
	if check != nil {
		redacted := *check
		redacted.Detail = loopStore.redactor.Text(check.Detail)
		check = &redacted
	}
	return loopStore.LoopStore.SetCloudCheck(ctx, id, check)
}

// Each decorator embeds the interface it wraps, so a method added to the
// store seam keeps compiling here and passes straight through. That is the
// right default for reads; a new *write* of free text has to be added below,
// and the tier-1 test that walks the interfaces is what says so.
type turns struct {
	store.TurnStore
	redactor *Redactor
}

func (turnStore turns) Create(ctx context.Context, turn *store.Turn) error {
	turnStore.clean(turn)
	return turnStore.TurnStore.Create(ctx, turn)
}

func (turnStore turns) Finish(ctx context.Context, turn *store.Turn) error {
	turnStore.clean(turn)
	return turnStore.TurnStore.Finish(ctx, turn)
}

func (turnStore turns) clean(turn *store.Turn) {
	if turn != nil {
		turn.ResultText = turnStore.redactor.Text(turn.ResultText)
	}
}

type events struct {
	store.EventStore
	redactor *Redactor
}

func (eventStore events) Insert(ctx context.Context, ev *store.Event) (int64, error) {
	if ev != nil {
		ev.Payload = eventStore.redactor.Text(ev.Payload)
	}
	return eventStore.EventStore.Insert(ctx, ev)
}

// Rewrite passes what clean makes of a payload through the redactor too,
// so a rewrite can only mask more: whatever clean returns, a held secret
// is not written back.
func (eventStore events) Rewrite(ctx context.Context, since int64, clean func(string) string) (int, error) {
	return eventStore.EventStore.Rewrite(ctx, since, func(payload string) string {
		return eventStore.redactor.Text(clean(payload))
	})
}

type messages struct {
	store.MessageStore
	redactor *Redactor
}

func (messageStore messages) Insert(ctx context.Context, msg *store.Message) error {
	if msg != nil {
		msg.Text = messageStore.redactor.Text(msg.Text)
		msg.SendError = messageStore.redactor.Text(msg.SendError)
	}
	return messageStore.MessageStore.Insert(ctx, msg)
}

func (messageStore messages) SetSendResult(ctx context.Context, id, failedAt int64, sendErr string) error {
	// The one that bit us: #146's leak was a transport error, stored here.
	return messageStore.MessageStore.SetSendResult(ctx, id, failedAt, messageStore.redactor.Text(sendErr))
}

func (messageStore messages) FailInterruptedSends(ctx context.Context, failedAt int64, sendErr string) ([]*store.Message, error) {
	// The hub's own fixed sentence today, but it is stored as a send error,
	// and that column is where #146's leak lived.
	return messageStore.MessageStore.FailInterruptedSends(ctx, failedAt, messageStore.redactor.Text(sendErr))
}
