// Package route implements Rulo's group-chat semantics: mention parsing,
// message persistence, and delivery (with wake) to loop runtimes.
package route

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/enes-alatas/rulo/internal/attach"
	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/store"
)

var mentionRe = regexp.MustCompile(`(?:^|[^\w@])@([A-Za-z0-9_-]+)`)

// BroadcastToken addresses every eligible loop of the group a message is
// posted in (ADR-0025). It is reserved: a loop cannot be named "all", so the
// token never competes with a real name.
const BroadcastToken = "all"

// broadcastTargets are the loops an @all in a channel reaches, minus the
// sender. Eligibility, as the operator settled it for #74 and ADR-0032 and
// ADR-0038 narrowed it: in the channel (member), not paused, not archived. A loop whose
// workstation is off stays eligible — its delivery queues and arrives when
// the machine is back, exactly as a direct mention does — while a paused
// loop is deliberately out, since pausing is the operator saying "leave this
// one alone".
//
// A channel is the hub's, so where the message was posted from — Telegram,
// the control room, a loop — does not narrow it further.
func (router *Router) broadcastTargets(loops []*store.Loop, fromLoopID string, member func(*store.Loop) bool) map[string]*store.Loop {
	targets := map[string]*store.Loop{}
	for _, loopRecord := range loops {
		if loopRecord.ID == fromLoopID || loopRecord.Status != store.StatusActive || !member(loopRecord) {
			continue
		}
		targets[loopRecord.ID] = loopRecord
	}
	return targets
}

// inChannel says whether a message said in a channel, and addressed to
// loopRecord, is delivered to it: a loop in the channel as stored, not as
// its prompt lists it, so a paused member is reached by a mention and only
// @all leaves it be.
func inChannel(channel *store.Channel) func(*store.Loop) bool {
	return func(loopRecord *store.Loop) bool {
		return loopRecord.Status != store.StatusArchived && slices.Contains(channel.LoopIDs, loopRecord.ID)
	}
}

// memberOf is inChannel for the channel a message names.
func (router *Router) memberOf(ctx context.Context, name string) (func(*store.Loop) bool, error) {
	if name == "" {
		return nil, errors.New("a group message names the channel it is said in")
	}
	channel, err := router.store.Channels().Get(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("channel %q: %w", name, err)
	}
	return inChannel(channel), nil
}

// The storm guard's limits per ordered loop pair per hour (ADR-0025,
// trial of #1971). stormLimit caps the deliveries sent by a turn that
// answers a loop, which is what stops loops answering each other forever,
// in a pair or around a ring. stormHardCap caps every delivery, so a loop
// that hands out work without end is bounded too.
const (
	stormLimit   = 12
	stormHardCap = 60
	stormWindow  = time.Hour
)

// The limit a storm drop hit, as its event and the send's answer name it.
const (
	stormByAnswers = "answers"
	stormByHardCap = "hard_cap"
)

// InboundMessage is anything entering the router: human input (web/telegram)
// or a loop's reply being fanned out.
type InboundMessage struct {
	Origin      string // store.Origin*
	Author      string // display name, no @
	FromLoopID  string // set when Origin == store.OriginLoop
	Text        string
	TGChatID    int64 // source chat (telegram origins)
	TGMessageID int64
	// TGBotLoopID is the loop whose bot saw the message; part of a telegram
	// message's identity, since message_id is numbered per bot.
	TGBotLoopID string
	// TGKey joins this message to the sightings other bots recorded of it,
	// which is how a bot that did not ingest it can still reply natively.
	TGKey string
	// SlackChannelID and SlackTS are a Slack message's identity (slack
	// origins), the same for every loop's app that heard it.
	SlackChannelID string
	SlackTS        string
	// ReplyToID is the message a native reply points at (0 = not a reply).
	// The surface adapter resolves it; the router never infers one.
	ReplyToID int64
	// ImplicitTo optionally targets a loop with no mention needed
	// (DM to a loop's bot, or POST /api/loops/{name}/message).
	ImplicitTo string // loop ID
	// Channel is the channel a group message was said in, as the room it
	// came through carries it. A group message always names one.
	Channel string
	// DMPerson is who a private conversation is with, owner_dm or
	// dm:<name> (ADR-0049, ADR-0050), set by the surface that heard the
	// person; "" otherwise.
	DMPerson string
	// Conversation optionally names the destination outright — the web
	// composer's declared destination (ADR-0026). Empty means derive it
	// from the origin. Callers pass a validated store.Conversation* value.
	Conversation string
	// Attachments are the files the message carries (#123), fetched and
	// kept only once the message is stored.
	Attachments []InboundAttachment
	// UploadID is a file the operator uploaded from the control room to
	// send with this message (#460), 0 for none. One that is not waiting
	// to be sent refuses the message with ErrUploadNotFound.
	UploadID int64
	// UploadSender is who sends UploadID, which must be theirs to send.
	UploadSender UploadSender
}

// MessagePayload is what KindMessage bus items carry (UI + telegram mirror).
type MessagePayload struct {
	store.Message
	FromLoopName string `json:"from_loop_name,omitempty"`
	// Attachments are the files the message carries (#460), as the
	// control room reads them.
	Attachments []*store.Attachment `json:"attachments,omitempty"`
	// OwnerDMChat is the telegram chat an owner_dm send was resolved to at
	// send time — pinned then so a DM arriving before bridge delivery
	// cannot redirect it. Internal delivery detail, not surfaced.
	OwnerDMChat int64 `json:"-"`
	// OwnerSlackUser is the Slack owner an owner_dm send was resolved to,
	// pinned the same way: an owner changed after the send does not receive
	// what was written to the one before.
	OwnerSlackUser string `json:"-"`
	// DMChat is the chat a dm:<name> send was resolved to at send time, the
	// Telegram chat id in decimal or the Slack DM channel, pinned the same
	// way (ADR-0049).
	DMChat string `json:"-"`
}

type Deliverer interface {
	Deliver(loopID string, env loop.Envelope) bool
}

type Router struct {
	store   store.Store
	bus     *bus.Bus
	deliver Deliverer
	log     *slog.Logger
	// files keeps attachments (#123); nil keeps none.
	files *attach.Files
	// redactName cleans a sender's file name first (SetFiles).
	redactName func(string) string
	// workstations reads the file a loop sends (SetWorkstations).
	workstations Workstations
	// cloudUploads is the files cloud loops' sessions posted ahead of
	// their sends, by call, each an unsent attachment row (ADR-0073).
	cloudMu      sync.Mutex
	cloudUploads map[cloudUploadKey]int64

	mu sync.Mutex
	// storm is each ordered pair's delivery times, "fromID→toID", and
	// stormAnswers the ones a turn answering a loop sent (stormAllow).
	storm        map[string][]time.Time
	stormAnswers map[string][]time.Time
	// answering is the loops whose turn in flight answers a loop, set by
	// StartTurn; what they send counts toward stormLimit.
	answering map[string]bool
	// sendBudget counts a loop's explicit sends this turn (ADR-0026);
	// StartTurn clears it at every turn start.
	sendBudget map[string]int
	// turnSends summarizes each send of the loop's current turn, so a
	// redelivered turn can be told what was already sent; cleared with the
	// budget.
	turnSends map[string][]string
	// collisions is each bot username met that is another loop's name,
	// logged once (logCollision).
	collisions map[string]bool

	// gate limits wrong link codes and logs strangers (ADR-0051).
	gate linkGate
}

func New(st store.Store, publisher *bus.Bus, deliverer Deliverer, log *slog.Logger) *Router {
	if log == nil {
		log = slog.Default()
	}
	return &Router{store: st, bus: publisher, deliver: deliverer, log: log,
		storm: map[string][]time.Time{}, stormAnswers: map[string][]time.Time{}, answering: map[string]bool{}}
}

// Mentions extracts unique lowercase mention tokens from a text.
func Mentions(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, match := range mentionRe.FindAllStringSubmatch(text, -1) {
		name := strings.ToLower(match[1])
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// conversationFor resolves the conversation a message belongs to (ADR-0026).
// An explicit destination wins: the web composer's picker, or the dm:<name>
// a surface names for a sender other than the owner (ADR-0049). Otherwise
// it derives from the origin: a DM to a loop's bot or app is that loop's
// owner_dm, the per-loop web composer is its control_room, and everything
// else — group traffic and loop replies — is the shared group.
func conversationFor(in InboundMessage) (kind, loopID string) {
	switch {
	case in.Conversation == store.ConversationGroup:
		return store.ConversationGroup, ""
	case in.Conversation != "":
		return in.Conversation, in.ImplicitTo
	case in.Origin == store.OriginTelegramDM, in.Origin == store.OriginSlackDM:
		return store.ConversationOwnerDM, in.ImplicitTo
	case in.Origin == store.OriginWeb && in.ImplicitTo != "":
		return store.ConversationControlRoom, in.ImplicitTo
	default:
		return store.ConversationGroup, ""
	}
}

// Ingest persists and routes one message. Returns store.ErrDuplicate when
// the same bot's poller re-reads a telegram message it already ingested, or
// when another loop's Slack app already stored a message this one heard.
func (router *Router) Ingest(ctx context.Context, in InboundMessage) error {
	mentions := Mentions(in.Text)
	conv, convLoopID := conversationFor(in)
	msg := &store.Message{
		TS:          time.Now().UnixMilli(),
		Origin:      in.Origin,
		Author:      in.Author,
		FromLoopID:  in.FromLoopID,
		Text:        in.Text,
		Mentions:    mentions,
		TGChatID:    in.TGChatID,
		TGMessageID: in.TGMessageID,
		TGBotLoopID: in.TGBotLoopID,
		TGKey:       in.TGKey,
		ReplyToID:   in.ReplyToID,

		SlackChannelID: in.SlackChannelID,
		SlackTS:        in.SlackTS,

		Conversation:       conv,
		ConversationLoopID: convLoopID,
		DMPerson:           in.DMPerson,
		Mirror:             inboundMirror(in.Origin),
	}
	if conv == store.ConversationGroup {
		msg.Channel = in.Channel
	}
	// Mentions, @all and a reply resolve among the loops of the channel the
	// message was said in (ADR-0038). A private message is in no channel,
	// and nothing below asks for it.
	var member func(*store.Loop) bool
	if conv == store.ConversationGroup {
		var err error
		if member, err = router.memberOf(ctx, msg.Channel); err != nil {
			return err
		}
	}

	// resolve recipients before persisting so delivered_to lands in one write
	loops, err := router.store.Loops().List(ctx)
	if err != nil {
		return err
	}
	var fromLoop *store.Loop
	for _, loopRecord := range loops {
		if loopRecord.ID == in.FromLoopID {
			fromLoop = loopRecord
		}
	}

	// A private conversation delivers exclusively to its own loop: names in
	// private text never add recipients (ADR-0025). Only the group resolves
	// mentions into deliveries.
	// A native reply is shown to the recipient as what it answers, and in
	// the group it addresses the message's author with no mention needed
	// (ADR-0025). A reply to a human addresses a human and wakes nobody;
	// the original's other recipients are never inherited.
	var replyTo *store.Message
	replyRef := ""
	if in.ReplyToID != 0 {
		target, err := router.store.Messages().Get(ctx, in.ReplyToID)
		if err != nil {
			router.log.Warn("reply target vanished", "id", in.ReplyToID, "err", err)
		} else {
			replyTo, replyRef = target, loop.MessageRef(target.ID)
		}
	}

	targets := map[string]*store.Loop{}
	if conv == store.ConversationGroup {
		targets = router.mentionTargets(loops, mentions, in.FromLoopID, member)
		if replyTo != nil && replyTo.FromLoopID != "" && replyTo.FromLoopID != in.FromLoopID {
			for _, loopRecord := range loops {
				if loopRecord.ID == replyTo.FromLoopID && member(loopRecord) {
					targets[loopRecord.ID] = loopRecord
				}
			}
		}
	}
	if in.ImplicitTo != "" {
		for _, loopRecord := range loops {
			// a group post from a loop's composer addresses that loop only
			// if it has a group to be addressed in
			if loopRecord.ID == in.ImplicitTo && loopRecord.Status != store.StatusArchived &&
				(conv != store.ConversationGroup || member(loopRecord)) {
				targets[loopRecord.ID] = loopRecord
			}
		}
	}

	var delivered []string
	for id := range targets {
		delivered = append(delivered, id)
	}
	msg.DeliveredTo = delivered

	if in.UploadID != 0 {
		if err := router.uploadWaiting(ctx, in.UploadID, in.UploadSender); err != nil {
			return err
		}
	}
	if err := router.store.Messages().Insert(ctx, msg); err != nil {
		return err // includes ErrDuplicate for telegram double-polls
	}
	// Only once the message is stored: the surface that lost the ingest
	// race has nothing to download.
	attachments := router.keepAttachments(ctx, msg.ID, in.Attachments)
	if in.UploadID != 0 {
		attachments = append(attachments, router.claimUpload(ctx, in.UploadID, msg.ID)...)
	}

	fromLoopName := ""
	if fromLoop != nil {
		fromLoopName = fromLoop.Name
	}
	router.bus.Publish(bus.Item{Kind: bus.KindMessage, LoopID: in.FromLoopID, Payload: &MessagePayload{
		Message:      *msg,
		FromLoopName: fromLoopName,
		Attachments:  attachments,
	}})

	// The guard cannot fire here while no caller sets FromLoopID: every
	// Ingest today is human-origin (the surfaces and the web composer),
	// and a loop's own message is written by Send, which guards and
	// delivers it directly. Which is why delivered_to above
	// is assembled from the targets and is still the truth — if a
	// loop-origin ingest path ever appears, that stops being so (#143).
	nowT := time.Now()
	for _, target := range targets {
		// counted as an answer: a guard that cannot fire today errs to the
		// tighter limit should it ever fire
		if in.FromLoopID != "" {
			if limit := router.stormAllow(in.FromLoopID, target.ID, true, nowT); limit != "" {
				router.recordStormDrop(ctx, in.FromLoopID, fromLoopName, target, limit)
				continue
			}
		}
		shown, copies := router.present(target, attachments)
		env := loop.MessageEnvelope(nowT, loop.Inbound{
			Origin:       in.Origin,
			Author:       in.Author,
			Text:         in.Text,
			Conversation: conv,
			Channel:      msg.Channel,
			FromLoop:     in.FromLoopID != "",
			TGChatID:     dmChatFor(in),
			Ref:          loop.MessageRef(msg.ID),
			ReplyTo:      replyRef,
			Attachments:  shown,
		})
		env.Files = copies
		if !router.deliver.Deliver(target.ID, env) {
			router.log.Warn("deliver to unknown runtime", "loop", target.Name)
		}
	}
	return nil
}

// mentionTargets is the loops a group message's mentions address among the
// members of its channel: each loop it names, by its name or its bot's
// username, and every active member for @all. A loop never addresses
// itself. A bot username that is another loop's name means that loop, as
// its name says: the hub refuses such a pair now, and one stored before
// that is logged, once (#1273).
func (router *Router) mentionTargets(loops []*store.Loop, mentions []string, fromLoopID string, member func(*store.Loop) bool) map[string]*store.Loop {
	byKey := map[string]*store.Loop{} // name and bot-username → loop
	for _, loopRecord := range loops {
		byKey[strings.ToLower(loopRecord.Name)] = loopRecord
	}
	for _, loopRecord := range loops {
		if loopRecord.TGBotUsername == "" {
			continue
		}
		key := strings.ToLower(loopRecord.TGBotUsername)
		if named, taken := byKey[key]; taken && named.ID != loopRecord.ID {
			router.logCollision(key, named, loopRecord)
			continue
		}
		byKey[key] = loopRecord
	}
	targets := map[string]*store.Loop{}
	for _, mention := range mentions {
		if mention == BroadcastToken {
			// deliberate broadcast: the union with the mentions and the
			// reply author is deduplicated by loop id, so a loop named
			// twice over is still delivered to once
			for id, loopRecord := range router.broadcastTargets(loops, fromLoopID, member) {
				targets[id] = loopRecord
			}
			continue
		}
		if loopRecord, ok := byKey[mention]; ok && loopRecord.ID != fromLoopID && member(loopRecord) {
			targets[loopRecord.ID] = loopRecord
		}
	}
	return targets
}

// logCollision logs, the first time it is met, a bot username that is
// another loop's name, which mentions of it no longer reach.
func (router *Router) logCollision(key string, named, bot *store.Loop) {
	router.mu.Lock()
	logged := router.collisions[key]
	if router.collisions == nil {
		router.collisions = map[string]bool{}
	}
	router.collisions[key] = true
	router.mu.Unlock()
	if !logged {
		router.log.Warn("a loop's bot username is another loop's name; mentions of it reach the loop of that name",
			"mention", key, "loop", named.Name, "bot_of", bot.Name)
	}
}

// DeliverAdoptedReply delivers a group message to the author of the message
// it answers, when that target was learned only after the message was
// ingested and delivered (#424). Ingest delivered it to whomever it
// mentioned; a native reply also addresses its target's author (ADR-0025),
// who is added here unless they already had it. Nothing is republished on
// the bus: the message is already there, and the control room reads the
// target on its next refresh.
func (router *Router) DeliverAdoptedReply(ctx context.Context, msg *store.Message) error {
	if msg.Conversation != store.ConversationGroup || msg.ReplyToID == 0 {
		return nil
	}
	target, err := router.store.Messages().Get(ctx, msg.ReplyToID)
	if err != nil {
		return err
	}
	if target.FromLoopID == "" || target.FromLoopID == msg.FromLoopID || slices.Contains(msg.DeliveredTo, target.FromLoopID) {
		return nil
	}
	author, err := router.store.Loops().Get(ctx, target.FromLoopID)
	if err != nil {
		return err
	}
	member, err := router.memberOf(ctx, msg.Channel)
	if err != nil || !member(author) {
		return err
	}
	if err := router.store.Messages().SetDelivered(ctx, msg.ID, append(slices.Clone(msg.DeliveredTo), author.ID)); err != nil {
		return err
	}
	attachments, err := router.store.Attachments().ByMessage(ctx, msg.ID)
	if err != nil {
		return err
	}
	shown, copies := router.present(author, attachments)
	env := loop.MessageEnvelope(time.Now(), loop.Inbound{
		Origin:       msg.Origin,
		Author:       msg.Author,
		Text:         msg.Text,
		Conversation: msg.Conversation,
		Channel:      msg.Channel,
		Ref:          loop.MessageRef(msg.ID),
		ReplyTo:      loop.MessageRef(target.ID),
		Attachments:  shown,
	})
	env.Files = copies
	if !router.deliver.Deliver(author.ID, env) {
		router.log.Warn("deliver to unknown runtime", "loop", author.Name)
	}
	return nil
}

// inboundMirror says where a message entering through Ingest already is.
// One that came in from a surface is on it by definition; anything else is a
// human writing in the control room, and nothing the operator authors leaves
// the hub (ADR-0032).
func inboundMirror(origin string) string {
	switch origin {
	case store.OriginTelegramGroup, store.OriginTelegramDM, store.OriginSlackChannel, store.OriginSlackDM:
		return store.MirrorMirrored
	default:
		return store.MirrorNotMirrored
	}
}

func dmChatFor(in InboundMessage) int64 {
	if in.Origin == store.OriginTelegramDM {
		return in.TGChatID
	}
	return 0
}

// stormAllow spends a delivery from one loop to another against the storm
// guard, and says which limit refused it, "" for none: the hard cap, which
// every delivery counts toward, or, for one sent by a turn answering a
// loop, the limit on answers.
func (router *Router) stormAllow(fromID, toID string, answering bool, now time.Time) string {
	key := fromID + "→" + toID
	router.mu.Lock()
	defer router.mu.Unlock()
	all := inWindow(router.storm[key], now)
	answers := inWindow(router.stormAnswers[key], now)
	router.storm[key], router.stormAnswers[key] = all, answers
	switch {
	case len(all) >= stormHardCap:
		return stormByHardCap
	case answering && len(answers) >= stormLimit:
		return stormByAnswers
	}
	router.storm[key] = append(all, now)
	if answering {
		router.stormAnswers[key] = append(answers, now)
	}
	return ""
}

// inWindow is the times still inside the storm guard's hour.
func inWindow(times []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-stormWindow)
	kept := times[:0]
	for _, sentAt := range times {
		if sentAt.After(cutoff) {
			kept = append(kept, sentAt)
		}
	}
	return kept
}

// stormLimitOf is the number a storm drop's limit allows an hour.
func stormLimitOf(limit string) int {
	if limit == stormByHardCap {
		return stormHardCap
	}
	return stormLimit
}

func (router *Router) recordStormDrop(ctx context.Context, fromID, fromName string, target *store.Loop, limit string) {
	router.log.Warn("storm guard dropped delivery", "from", fromName, "to", target.Name, "limit", limit)
	event := &store.Event{
		LoopID:  fromID,
		TS:      time.Now().UnixMilli(),
		Type:    store.EventTypeHub,
		Subtype: "storm_drop",
		Payload: fmt.Sprintf(`{"from":%q,"to":%q,"limit":%q,"limit_per_hour":%d}`, fromName, target.Name, limit, stormLimitOf(limit)),
	}
	if _, err := router.store.Events().Insert(ctx, event); err == nil {
		router.bus.Publish(bus.Item{Kind: bus.KindAgentEvent, LoopID: fromID, Payload: event})
	}
}
