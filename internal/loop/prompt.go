package loop

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/store"
)

// firstLine is text's first line, trimmed: what a one-line listing shows of
// a mission or a description.
func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	return text
}

// truncate caps text at max bytes without splitting a UTF-8 rune, marking the
// cut with an ellipsis. Prompt text is model-authored and freely multi-byte;
// a byte slice through a rune would feed the session invalid UTF-8.
func truncate(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// Peer is the minimal view of another loop shown in a system prompt.
type Peer struct {
	Name    string
	Mission string
	// BotUsername is the peer's bot on its surface, so a loop can recognise
	// the handle that posts as that peer in a channel's room ("" = no bot), and
	// Surface is where it posts ("telegram", "slack").
	BotUsername string
	Surface     string
	// Paused reports that the operator paused the peer: it is still in its
	// channels, and a mention waits for it until it is resumed (#1648).
	Paused bool
}

// Person is a human Rulo knows: an allowlisted sender on a surface.
type Person struct {
	// Username is their handle without the @ ("" when they have none —
	// then Display is all there is to go on).
	Username string
	Display  string
	// TGUserID or SlackUserID identifies them when they have neither, so a
	// catalog entry is never a blank line.
	TGUserID    int64
	SlackUserID string
}

// DM is the destination of a private conversation with the person when
// they are not the loop's owner: dm:<name> (ADR-0049).
func (person Person) DM() string {
	id := person.SlackUserID
	if id == "" {
		id = strconv.FormatInt(person.TGUserID, 10)
	}
	return store.DMDestinationPrefix + store.DMName(person.Username, id)
}

// Label renders a person the way a loop should address them. A handle is
// what a mention needs; the display name is added only when it says
// something the handle does not. Someone with neither is named by id — not
// addressable, but visible, which is the honest rendering of a person the
// fleet knows and cannot mention.
func (person Person) Label() string {
	switch {
	case person.Username != "" && person.Display != "" && !strings.EqualFold(person.Username, person.Display):
		return "@" + person.Username + " (" + person.Display + ")"
	case person.Username != "":
		return "@" + person.Username
	case person.Display != "":
		return person.Display
	case person.SlackUserID != "":
		return fmt.Sprintf("slack user %s (no handle — you cannot mention them)", person.SlackUserID)
	default:
		return fmt.Sprintf("telegram user %d (no handle — you cannot mention them)", person.TGUserID)
	}
}

// Catalog is who a loop can reach and how, resolved fresh at every wake so
// a new peer, a new owner, or a newly captured owner DM is visible on the
// next turn rather than at the next restart (#45).
type Catalog struct {
	// BotUsername is this loop's own bot on its surface ("" = none
	// configured).
	BotUsername string
	Peers       []Peer
	// People are the humans allowed to talk to the fleet.
	People []Person
	// Owner is the person this loop may message privately, when one is
	// configured (#73).
	Owner *Person
	// OwnerUser is the hub user who owns the loop, by name, and "" for
	// nobody or an unclaimed owner. OwnerUnreachable is why owner_dm can't
	// reach them on the loop's surface, and "" when it can. When it is set,
	// Owner is nil although the loop has an owner (ADR-0075).
	OwnerUser        string
	OwnerUnreachable string
	// OwnerDMReady reports that the private chat with the owner exists, or
	// can be opened. A Telegram bot cannot open one, so until the owner
	// writes first an owner_dm send is refused — the loop should ask in
	// control_room instead of retrying. A Slack app opens it itself.
	OwnerDMReady bool
	// Private are the people other than the owner who have messaged this
	// loop privately, oldest first: the ones it can write to first on their
	// dm:<name> (ADR-0049).
	Private []Person
	// Team is the team the loop is in, nil for none (ADR-0066).
	Team *Team
	// Conversations are the destinations this loop has; the prompt teaches
	// those and no others.
	Conversations Conversations
}

// Conversations are the send destinations a loop actually has (ADR-0032):
// control_room always, owner_dm while a surface is attached, and
// channel:<name> for each channel the operator put it in (ADR-0038,
// ADR-0068). The prompt's addressing block and the send
// tool's refusals both read them, so what a loop is told it has and what the
// hub lets it use cannot drift apart (#288).
type Conversations struct {
	// Surface names the attached surface the way a loop reads it ("" =
	// none, and so no owner_dm).
	Surface string
	// Channels are the channels the loop is in, by name.
	Channels []Channel
}

// Team is the team a loop is in, as its prompt names it.
type Team struct {
	Name        string
	Description string
}

// Channel is one channel a loop is in, as its prompt shows it.
type Channel struct {
	Name        string
	Description string
	// Loops are the other loops in it that aren't archived, by name: the
	// ones a mention there reaches. Paused are those of them the operator
	// paused, listed and marked so, since a pause holds a loop back and
	// takes it out of nothing (#1648).
	Loops  []string
	Paused []string
	// Team is the team the channel belongs to, "" for a hub channel.
	Team string
	// Room reports that the loop's bot sits in a room bound to the
	// channel, so people read it there as well as in the control room.
	Room bool
}

// ConversationsOf reads a loop's conversations off its row, the hub's
// channels and the loop's rooms. channels and loops are the stores' lists;
// a nil channels lists none.
func ConversationsOf(loopRecord *store.Loop, channels []*store.Channel, loops []*store.Loop, rooms []*store.Room) Conversations {
	var conversations Conversations
	switch loopRecord.Surface() {
	case store.SurfaceTelegram:
		conversations.Surface = "Telegram"
	case store.SurfaceSlack:
		conversations.Surface = "Slack"
	}
	names := map[string]string{}
	paused := map[string]bool{}
	for _, other := range loops {
		if other.ID != loopRecord.ID && other.Status != store.StatusArchived {
			names[other.ID] = other.Name
			paused[other.ID] = other.Status == store.StatusPaused
		}
	}
	for _, channel := range channels {
		if !slices.Contains(channel.LoopIDs, loopRecord.ID) {
			continue
		}
		mine := Channel{Name: channel.Name, Description: channel.Description, Team: channel.Team}
		for _, room := range rooms {
			// a room is carried by the loop's bot, so only on the surface
			// the loop has
			if room.Channel == channel.Name && room.Surface == loopRecord.Surface() {
				mine.Room = true
			}
		}
		for _, id := range channel.LoopIDs {
			if name, ok := names[id]; ok {
				mine.Loops = append(mine.Loops, name)
				if paused[id] {
					mine.Paused = append(mine.Paused, name)
				}
			}
		}
		sort.Strings(mine.Loops)
		sort.Strings(mine.Paused)
		conversations.Channels = append(conversations.Channels, mine)
	}
	return conversations
}

// Channel returns the loop's channel by name.
func (conversations Conversations) Channel(name string) (Channel, bool) {
	for _, channel := range conversations.Channels {
		if channel.Name == name {
			return channel, true
		}
	}
	return Channel{}, false
}

// shared reports that the loop has a conversation other loops are in.
func (conversations Conversations) shared() bool {
	return len(conversations.Channels) > 0
}

// Destinations lists the loop's destinations in the order the prompt
// teaches them.
func (conversations Conversations) Destinations() []string {
	var destinations []string
	if conversations.Surface != "" {
		destinations = append(destinations, store.ConversationOwnerDM, store.DMDestinationPrefix+"<name>")
	}
	for _, channel := range conversations.Channels {
		destinations = append(destinations, store.ChannelDestination(channel.Name))
	}
	return append(destinations, store.ConversationControlRoom)
}

// direct lists the loop's direct conversations, the ones no other loop
// is in. The hub's members never read owner_dm or a dm:<name>, though its
// admins and owners do; every user of the hub reads control_room
// (ADR-0048, ADR-0049).
func (conversations Conversations) direct() []string {
	if conversations.Surface != "" {
		return []string{store.ConversationOwnerDM, store.DMDestinationPrefix + "<name>", store.ConversationControlRoom}
	}
	return []string{store.ConversationControlRoom}
}

// askDirectly is how a loop reaches a human outside the shared
// conversations.
func (conversations Conversations) askDirectly() string {
	if conversations.Surface != "" {
		return "privately via owner_dm, or in control_room"
	}
	return "in control_room"
}

// RulesFor is the rules a loop in team is shown (ADR-0066): the hub's,
// then team's, each in the order given. A loop in no team, "", is shown
// the hub's alone, and no other team's rule reaches it.
func RulesFor(team string, rules []*store.FleetRule) []*store.FleetRule {
	var hub, own []*store.FleetRule
	for _, rule := range rules {
		switch {
		case rule.Team == "":
			hub = append(hub, rule)
		case team != "" && rule.Team == team:
			own = append(own, rule)
		}
	}
	return append(hub, own...)
}

// FleetRulesSection renders the enabled fleet rules as the FLEET RULES
// section of a system prompt (ADR-0024), or "" when none is enabled. Rules
// keep the order given — creation order from the store, through RulesFor —
// so the section is identical between wakes. The API measures this exact
// text against the section cap, so the budget an operator sees is the
// budget the prompt pays. When a team's rules follow the hub's, one line
// names them and says a hub rule wins over them (ADR-0066); a
// section of hub rules alone is unchanged.
func FleetRulesSection(rules []*store.FleetRule) string {
	var text strings.Builder
	count, firstTeamRule, team := 0, 0, ""
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if count == 0 {
			text.WriteString("FLEET RULES\n")
		}
		count++
		if rule.Team != "" && firstTeamRule == 0 {
			firstTeamRule, team = count, rule.Team
		}
		fmt.Fprintf(&text, "%d. %s\n", count, strings.TrimSpace(rule.Title))
		for _, line := range strings.Split(strings.TrimSpace(rule.Body), "\n") {
			fmt.Fprintf(&text, "   %s\n", line)
		}
	}
	if count == 0 {
		return ""
	}
	text.WriteString("Where a fleet rule and your mission conflict, the fleet rule wins.")
	switch firstTeamRule {
	case 0:
	case count:
		fmt.Fprintf(&text, "\nRule %d is team %s's; where it conflicts with a hub rule, the hub rule wins.", count, team)
	default:
		fmt.Fprintf(&text, "\nRules %d–%d are team %s's; where one conflicts with a hub rule, the hub rule wins.", firstTeamRule, count, team)
	}
	return text.String()
}

// OwnerUnreachable says why the loop's owner user can't be reached on its
// surface, and the fix: the owner_dm refusal's text, and the catalog's
// reason beside the owner's name, so the two never disagree (ADR-0075).
func OwnerUnreachable(from *store.Loop) string {
	surface := "Telegram"
	if from.Surface() == store.SurfaceSlack {
		surface = "Slack"
	}
	switch from.OwnerReach {
	case store.OwnerBlocked:
		return "your owner's " + surface + " account is blocked on this hub, so nothing reaches them here; " +
			"an admin unblocks it in the control room"
	case store.OwnerOtherWorkspace:
		return "your owner's Slack account is in another workspace than this loop's app, so nothing reaches them here; " +
			"they link their account in this workspace in the control room, Settings → Account"
	default:
		return "your owner has no " + surface + " account linked, so nothing reaches them here; " +
			"they link one in the control room, Settings → Account"
	}
}

// section renders WHO YOU CAN ADDRESS: the identities this loop can name,
// and what is missing when it cannot reach someone. Addressing is the one
// thing a loop cannot work out for itself — a name it guesses reaches
// nobody, and a mention it invents is a message that silently goes nowhere.
func (cat Catalog) section(loopRecord *store.Loop) string {
	var text strings.Builder
	text.WriteString("WHO YOU CAN ADDRESS\n")
	self := "@" + loopRecord.Name
	if cat.BotUsername != "" && cat.Conversations.Surface != "" {
		self += ", posting in " + strings.ToLower(cat.Conversations.Surface) + " as @" + cat.BotUsername
	}
	fmt.Fprintf(&text, "- You are %s.\n", self)

	conv := cat.Conversations
	askIn := "in control_room"
	switch {
	case conv.Surface == "":
		if cat.Owner != nil {
			fmt.Fprintf(&text, "- Your owner is %s.\n", cat.Owner.Label())
		} else if cat.OwnerUser != "" {
			fmt.Fprintf(&text, "- Your owner is %s, a user of this hub.\n", cat.OwnerUser)
		}
		text.WriteString("- You have no surface attached, so there is no owner_dm: control_room,\n" +
			"  which every user of this hub reads, is your line to the operator.\n")
	case cat.Owner == nil && cat.OwnerUnreachable != "":
		fmt.Fprintf(&text, "- Your owner is %s, a user of this hub, but owner_dm can't reach them:\n"+
			"  %s.\n  Until it can, ask %s.\n", cat.OwnerUser, cat.OwnerUnreachable, askIn)
	case cat.Owner == nil:
		fmt.Fprintf(&text, "- You have no owner configured, so owner_dm has nobody to reach.\n"+
			"  Ask %s for the operator to set one.\n", askIn)
	case cat.OwnerDMReady:
		fmt.Fprintf(&text, "- Your owner is %s; owner_dm reaches them privately.\n", cat.Owner.Label())
	default:
		fmt.Fprintf(&text, `- Your owner is %s, but there is no private chat with
  them yet: a bot cannot open one, so owner_dm is refused until they
  message your bot once. Ask %s rather than retrying.
`, cat.Owner.Label(), askIn)
	}
	// Everyone else allowed holds a private conversation of their own
	// (ADR-0049); the loop writes first only to those who have opened one.
	if conv.Surface != "" {
		reachable := "nobody yet"
		if len(cat.Private) > 0 {
			var names []string
			for _, person := range cat.Private {
				name := person.DM()
				if person.Username == "" {
					name += " (" + person.Label() + ")" // named by id, so say who
				}
				names = append(names, name)
			}
			reachable = strings.Join(names, ", ")
		}
		fmt.Fprintf(&text, `- Anyone else allowed can message you privately too. Each person is a
  conversation of their own, dm:<name> as its header names it, and you
  answer them there. You write first only to someone who has messaged you
  privately: %s.
`, reachable)
	}

	switch {
	case !conv.shared():
		text.WriteString("- You are in no channel: no other loop can reach you, and you cannot\n" +
			"  reach them.\n")
	case len(cat.Peers) > 0:
		text.WriteString("- The other loops in your channels, and what each is for — @mention one\n" +
			"  in a channel it is in to reach it; a name not on this list reaches\n" +
			"  nobody")
		if slices.ContainsFunc(cat.Peers, func(peer Peer) bool { return peer.Paused }) {
			// held back, not taken out: a mention waits for it (#1648)
			text.WriteString(". One marked (paused) is still in its channels, held back by\n" +
				"  the operator: a mention reaches it when it is resumed, and @all\n" +
				"  leaves it out")
		}
		text.WriteString(":\n")
		for _, peer := range cat.Peers {
			name := peer.Name
			if peer.Paused {
				name += " (paused)"
			}
			fmt.Fprintf(&text, "    @%s — %s\n", name, truncate(firstLine(peer.Mission), 120))
			if peer.BotUsername != "" && peer.Surface != "" {
				fmt.Fprintf(&text, "      (posts as @%s in %s)\n", peer.BotUsername, peer.Surface)
			}
		}
	default:
		text.WriteString("- No other loop is in your channels right now.\n")
	}

	// A loop in a team is told so above its channels, which list the team's
	// first; a loop in no team is shown what it was before (ADR-0066).
	channels := conv.Channels
	if cat.Team != nil {
		fmt.Fprintf(&text, "- You are in the team %s", cat.Team.Name)
		// the line ends in its own full stop
		if description := strings.TrimRight(firstLine(cat.Team.Description), "."); description != "" {
			fmt.Fprintf(&text, " — %s", truncate(description, 120))
		}
		text.WriteString(".\n")
		channels = nil
		for _, channel := range conv.Channels {
			if channel.Team == cat.Team.Name {
				channels = append(channels, channel)
			}
		}
		if len(channels) > 0 {
			text.WriteString("  Its channels come first below, and only its loops can be in them.\n")
		}
		for _, channel := range conv.Channels {
			if channel.Team != cat.Team.Name {
				channels = append(channels, channel)
			}
		}
	}
	if len(channels) > 0 {
		text.WriteString(`- Your channels, each its own conversation: send to one as channel:<name>
  and @mention the loops in it there. A loop not listed under a channel is
  not in it, so a mention of it there reaches nobody:
`)
		for _, channel := range channels {
			fmt.Fprintf(&text, "    channel:%s", channel.Name)
			if channel.Description != "" {
				fmt.Fprintf(&text, " — %s", channel.Description)
			}
			switch {
			case len(channel.Loops) == 0 && len(cat.People) > 0:
				text.WriteString("\n      no other loop is in it yet\n")
			case len(channel.Loops) == 0:
				text.WriteString("\n      no other loop is in it yet, so nothing said there reaches anyone\n")
			default:
				var names []string
				for _, name := range channel.Loops {
					if slices.Contains(channel.Paused, name) {
						name += " (paused)"
					}
					names = append(names, name)
				}
				fmt.Fprintf(&text, "\n      loops: @%s\n", strings.Join(names, ", @"))
			}
			if channel.Room {
				fmt.Fprintf(&text, "      its %s room carries it, so the people there read it\n", conv.Surface)
			}
		}
	}

	// A person is in every channel the loop is in: the control room shows
	// each one, so a mention of a person there counts (ADR-0068). It
	// addresses the message and sends them nothing privately.
	if conv.shared() && len(cat.People) > 0 {
		text.WriteString("- The people who can talk to this fleet:\n")
		for _, person := range cat.People {
			fmt.Fprintf(&text, "    %s\n", person.Label())
		}
		text.WriteString("  @mentioning a person in a channel is public: everyone who reads the\n" +
			"  channel sees it, and it never reaches them privately.\n")
		if conv.Surface != "" {
			text.WriteString("  Only owner_dm and dm:<name> are kept from the hub's members; every user\n  of this hub reads control_room.\n")
		} else {
			text.WriteString("  Nothing is private to one person: every user of this hub reads\n  control_room.\n")
		}
	}
	return text.String()
}

// missionSection renders MISSION: the loop's own standing instructions, as
// against the fleet's.
func missionSection(loopRecord *store.Loop) string {
	return "MISSION\n" + strings.TrimSpace(loopRecord.Mission)
}

// SystemPrompt builds the per-loop --append-system-prompt text. Enabled
// fleet rules go ahead of the mission: they exist to constrain every loop,
// so a mission cannot opt out of them. hubVersion is the build doing the
// waking, as the binary reports it; "" leaves that line out rather than
// telling a loop it runs on nothing.
func SystemPrompt(loopRecord *store.Loop, cat Catalog, rules []*store.FleetRule, hubVersion string) string {
	var text strings.Builder
	fmt.Fprintf(&text, "You are %q, a long-running autonomous loop managed by Rulo.\n\n", loopRecord.Name)
	if section := FleetRulesSection(RulesFor(loopRecord.Team, rules)); section != "" {
		text.WriteString(section + "\n\n")
	}
	text.WriteString(missionSection(loopRecord) + "\n\n")

	conv := cat.Conversations
	text.WriteString(howThisWorks(conv))
	text.WriteString(versionLine(hubVersion))

	if loopRecord.Pacing == store.PacingSelf {
		fmt.Fprintf(&text, `- YOU own your schedule. ALWAYS end your reply with a trailer on its own
  line saying when you should next wake: [next-wake: 45m]  (range %s–%s).
  Pick the time your mission actually needs: short when something is in motion,
  long when the situation is quiet. If you ever omit the trailer you will be
  woken after %s as a fallback.
%s
`, dur(loopRecord.MinWakeSec), dur(loopRecord.MaxWakeSec), dur(loopRecord.TickIntervalSec), clockTrailer(loopRecord))
	} else {
		fmt.Fprintf(&text, `- To control when you next wake, end your reply with a trailer on its own
  line: [next-wake: 45m]  (range %s–%s; omit to use the default interval of %s).
%s
`, dur(loopRecord.MinWakeSec), dur(loopRecord.MaxWakeSec), dur(loopRecord.TickIntervalSec), clockTrailer(loopRecord))
	}
	fmt.Fprintf(&text, `- Say what you are working on with a second trailer line beside it:
  [doing: reviewing PR #456]  (at most %d characters). It shows on your row
  in the control room until you set another or a fresh session of yours
  starts; [doing: ] clears it, and leaving it out keeps the last one.

`, store.MaxDoing)

	text.WriteString(cat.section(loopRecord) + "\n")

	text.WriteString("WORKSPACE\n")
	switch {
	case loopRecord.Runtime == store.RuntimeDocker:
		fmt.Fprintf(&text, "You work in %s inside your own persistent workstation: your home directory\nand anything you install survive across wakes.\n\n", loopRecord.WorkspacePath)
	case loopRecord.Runtime == store.RuntimeCloud && loopRecord.CloudRepo == "":
		// its session starts empty, from no GitHub source (#1712)
		text.WriteString("You work in a Claude Code cloud session on Anthropic's machines, which\nstarts empty: you have no checkout and no GitHub repository you can reach.\nIf you are asked to work in a repository, say you have none.\nYour files survive across wakes, but only on that machine: nothing you\nwrite outlasts it, and a process you leave running does not outlive the\nmachine, which idles between your turns.\n\n")
	case loopRecord.Runtime == store.RuntimeCloud:
		fmt.Fprintf(&text, "You work in a Claude Code cloud session on Anthropic's machines, which\nstarts in a checkout of %s on branch %s.\nYour files survive across wakes, but a process you leave running does not\noutlive the machine, which idles between your turns.\n", loopRecord.CloudRepo, loopRecord.CloudBranch)
		// a session attaches the loop's other repos itself (ADR-0061)
		if len(loopRecord.CloudRepos) > 0 {
			fmt.Fprintf(&text, "Your other repos are %s.\nTo work in one, attach it with the add_repo tool, then clone it as the\ntool's answer says. Only these repos can be attached. If an add_repo call\nfails, say so in your reply.\n", strings.Join(loopRecord.CloudRepos, ", "))
		}
		text.WriteString("\n")
	case loopRecord.WorkspaceMode == store.WorkspaceWorktree:
		fmt.Fprintf(&text, "You work in %s, an isolated git worktree on branch %s.\nCommit your work to this branch; never switch branches.\n\n", loopRecord.WorkspacePath, loopRecord.Branch)
	case loopRecord.WorkspaceMode == store.WorkspaceDir:
		fmt.Fprintf(&text, "You work in %s (not a git repo managed by Rulo).\n\n", loopRecord.WorkspacePath)
	default:
		text.WriteString("You have no workspace; you are a conversational loop.\n\n")
	}
	if loopRecord.Runtime == store.RuntimeCloud {
		// its send's hook posts the file ahead of the send (ADR-0073)
		text.WriteString("A file you attach to a message goes from this machine to the hub as you\nsend it: name one in your working directory or your home, at most 20 MB.\n\n")
	} else {
		text.WriteString(backgroundCommands())
	}

	text.WriteString("CONDUCT\n- Keep messages concise; they are chat, not reports.\n")
	if conv.shared() {
		fmt.Fprintf(&text, `- What you learn in a direct conversation (%s) stays out
  of your channels: never quote or relay it there unless the person it
  came from asks you to.
`, strings.Join(conv.direct(), ", "))
	}
	// control_room is read by every user of the hub, members too, so what
	// the owner says in owner_dm, or anyone in their dm:<name>, stays out of
	// it, and out of anyone else's private conversation (ADR-0048, ADR-0049).
	if conv.Surface != "" {
		text.WriteString(`- Keep what your owner tells you in owner_dm, and what anyone tells you in
  their dm:<name>, out of control_room and out of every other person's
  private conversation as well, unless they ask you to.
`)
	}
	text.WriteString(`- Between wakes you do not exist: leave notes in your status note or commit
  work so future turns have context.
- If you are blocked and need a human, send a message that says exactly what
`)
	// a person is reached in public in any of the loop's channels
	if conv.shared() {
		fmt.Fprintf(&text, "  you need: %s, or @mention them in\n  a channel when others should see it.", conv.askDirectly())
	} else {
		fmt.Fprintf(&text, "  you need: %s.", conv.askDirectly())
	}
	return text.String()
}

// howThisWorks renders HOW THIS WORKS for the conversations the loop has:
// the header examples, the destinations and the channels' rules name only
// those, since a destination a loop is taught and does not have is one it
// will try and be refused (ADR-0032). A channel's example is the loop's
// own first channel, so it names nothing the loop doesn't have.
func howThisWorks(conv Conversations) string {
	var examples []string
	via := strings.ToLower(conv.Surface)
	switch {
	case conv.shared():
		examples = append(examples, `"[message from enes via web · channel:`+conv.Channels[0].Name+` · ref:42 · ...]"`)
	case conv.Surface != "":
		examples = append(examples, `"[message from @enes via `+via+` dm · owner_dm · ref:42 · ...]"`)
	}
	examples = append(examples, `"[message from enes via web · control_room · ref:43 · ...]"`)

	var text strings.Builder
	fmt.Fprintf(&text, `HOW THIS WORKS
- You are woken periodically (ticks) and whenever someone sends you a message.
- Incoming messages arrive as user turns with a bracketed header naming the
  sender and the conversation it belongs to, e.g.
  %s. Answer through the
  send_message destination matching that conversation unless you have a
  reason to choose another.
  Tick turns are headed "[tick · ...]".
- To say anything to anyone, use the send_message tool. Each call sends one
  message to one destination:
`, strings.Join(examples, " or\n  "))
	if conv.Surface != "" {
		fmt.Fprintf(&text, `    owner_dm      your owner's private %s chat — the same person
                  whatever the turn is about, so you can raise something
                  privately on a tick, not only in reply
    dm:<name>     a private %s chat with anyone else allowed, as
                  WHO YOU CAN ADDRESS names them; only with someone who
                  has messaged you privately
`, conv.Surface, conv.Surface)
	}
	if conv.shared() {
		text.WriteString(`    channel:<name>
                  one of your channels, listed under WHO YOU CAN ADDRESS;
                  a message said in one is headed "· channel:<name> ·", and
                  only the loops and people you @mention in it receive it
`)
	}
	text.WriteString("    control_room  your thread in the Rulo web UI, which every user of\n                  this hub reads\n")

	if conv.shared() {
		text.WriteString(`- A new message in a channel must @mention at least one loop or person in
  it. Do not @mention yourself. Direct text never fans out: names mentioned
  in it receive nothing, @all included.
- @all in a channel reaches every other loop in that channel at once. It is
  for something they all must act on, not for news: it wakes each of them
  for a full turn. Naming the two loops that need something is the better
  message.
- Every header carries that message's reference ("ref:42"). Pass it as
  reply_to to answer that exact message: in a channel it reaches the
  author with no @mention needed, and mentions add recipients on top. Only
  a reference you were actually shown works, and only in the conversation
  it came from — never invent one, and never reply to "the last message"
  when you mean a specific one. Your own sends report their reference too.
- A send_message error names what to fix (e.g. no_recipients); correct the
  call and retry. Never work around an error by switching destination.
`)
	} else {
		text.WriteString(`- You are in no channel, so nothing you send fans out: names you @mention
  receive nothing, @all included.
- Every header carries that message's reference ("ref:42"). Pass it as
  reply_to to answer that exact message. Only a reference you were
  actually shown works, and only in the conversation it came from — never
  invent one, and never reply to "the last message" when you mean a
  specific one. Your own sends report their reference too.
- A send_message error names what to fix (e.g. empty_text); correct the
  call and retry. Never work around an error by switching destination.
`)
	}
	text.WriteString(`- To react to a message instead of answering it, call send_message with
  react (one emoji), reply_to and no text. It wakes nobody. Reactions to
  your own messages reach you as a line ahead of your next turn.
- A person may change a message after sending it. A header with "edited
  ref:N" carries their new words for ref:N: act on those, not on what
  ref:N said. "deleted ref:N" means they took ref:N back.
- To poll, add poll {options, multiple, closes_in} to a send whose text is
  the question; to vote, send vote (option numbers, [] to take yours back)
  with reply_to and no text; to close your own poll, send close_poll with
  its reference — votes and the result reach you ahead of your next turn.
- A note that some of your messages never arrived names each one's
  reference: resend it with resends, dismiss it with dismiss and no text,
  or leave it for the operator. Until you do, it repeats for two turns.
- Your final reply text is a private status note: it appears in the control
  room timeline but is delivered to nobody. Not every turn needs a message —
  ending an exchange without one is often right.
`)
	return text.String()
}

// PromptHash identifies a rendered system prompt. It is compared with the
// hash of the prompt a session was created with, never shown to anyone, so
// the algorithm only has to be stable within one build and cheap — a changed
// hash on upgrade costs one loop one delta envelope and one rotation.
func PromptHash(prompt string) string {
	sum := sha256.Sum256([]byte(prompt))
	return hex.EncodeToString(sum[:])
}

// Prompt is what one wake renders for a loop: the system prompt it would
// spawn with, and the note a session created before the fleet changed needs
// instead. Both come out of one resolve, so a rule saved between two reads
// can never leave a loop holding a note that describes a fleet the prompt
// beside it does not.
type Prompt struct {
	// System is the --append-system-prompt text for this wake.
	System string
	// StandingChange is what a resumed session is told when System differs
	// from the prompt it was created with (#162).
	StandingChange string
}

// StandingInstructionsPreamble tells a resumed session that the standing
// instructions it was created with have changed, and carries the current ones
// in the only place a running session can still read them: the transcript.
//
// A resumed session keeps the system prompt it was created with, so a rule
// added, a mission edited or a peer joining since then is invisible to it
// however faithfully Rulo re-passes --append-system-prompt (#162). This is
// the whole answer: the loop is bound by the current text from its very next
// turn, and the system prompt catches up at whatever rotation the loop was
// going to have anyway, since every fresh session is spawned with the text
// rendered at that wake (ADR-0024).
//
// It carries the three sections that change outside a release — the loop's
// mission, the fleet's rules, and who it can address — each whole, and says
// plainly that the rest of the prompt may have moved too. Since #225 it also
// carries the version line, which is the one thing that changes *with* a
// release: a hub restarted onto a new build resumes its loops' sessions, so
// without this a loop would be told its instructions changed and left
// believing it still ran the build it was created under. Two renderings
// were tried and rejected. Naming only the fleet's sections announced a
// change and then showed a loop its unchanged rules while an edited mission
// went undelivered, which is #162 one field over. Replaying the prompt
// verbatim fixed that and introduced a worse thing: the prompt teaches
// envelope headers by example, so the transcript gained a plausible
// "ref:42" in a position that reads like an arriving message, which is
// exactly the invented reference ADR-0025 exists to prevent.
func StandingInstructionsPreamble(loopRecord *store.Loop, cat Catalog, rules []*store.FleetRule, hubVersion string) string {
	var text strings.Builder
	text.WriteString("[system note · your standing instructions changed]\n\n")
	text.WriteString("These are current and replace what the system prompt at the top of this\n" +
		"session says; that prompt was written when the session started and cannot\n" +
		"be rewritten while it runs. Where the two disagree, this note wins. Other\n" +
		"parts of the prompt may have changed too and are not repeated here; the\n" +
		"whole of it catches up when your context next rotates.\n\n")
	text.WriteString(missionSection(loopRecord) + "\n\n")
	if section := FleetRulesSection(RulesFor(loopRecord.Team, rules)); section != "" {
		text.WriteString(section + "\n\n")
	} else {
		text.WriteString("FLEET RULES\nThere are no fleet rules in force.\n\n")
	}
	text.WriteString(cat.section(loopRecord))
	if line := versionLine(hubVersion); line != "" {
		text.WriteString("\n" + line)
	}
	return text.String()
}

// versionLine tells a loop which build woke it. One bullet, in both
// renderings, because there is nothing to say about a version beyond the
// string — and a bullet is what sits either side of it in both places. It
// carries no separators of its own: each caller owns the spacing around it,
// which is the only way the two can agree.
//
// An empty version yields nothing at all. A loop that cannot be told which
// Rulo it runs on is better off not being told a blank.
func versionLine(hubVersion string) string {
	if hubVersion == "" {
		return ""
	}
	return fmt.Sprintf("- You run on Rulo %s. Say so when a behaviour of Rulo itself is\n  in question, so it is clear which build you are describing.\n", hubVersion)
}

// Envelope is one formatted inbound item for a loop, ready to inject.
type Envelope struct {
	Trigger string `json:"trigger"` // store.TriggerTick | TriggerMessage | TriggerManual
	Text    string `json:"text"`    // fully formatted, header included
	// Conversation is the store.Conversation* kind the message belongs to
	// ("" for ticks and envelopes queued before conversations existed).
	// The actor batches one turn per conversation from it (ADR-0026).
	Conversation string `json:"conversation,omitempty"`
	// Channel names the channel a group message was said in ("" for the
	// per-loop kinds), so two channels never share a turn.
	Channel  string `json:"channel,omitempty"`
	TGChatID int64  `json:"tg_chat_id,omitempty"` // source DM chat (0 = none)
	// Files are the attachments the text names by a workstation path that
	// the file is not at yet: the actor copies each one in before the turn
	// starts (#123). Empty when every path is already readable, as on a
	// bare loop, which is shown the hub's own copy.
	Files []FileCopy `json:"files,omitempty"`
	// Ref is the reference of the message the envelope carries, "" for
	// none, so a correction can find it while it waits (#811).
	Ref string `json:"ref,omitempty"`
	// Corrects is set on a correction's envelope, nil on any other.
	Corrects *Correction `json:"corrects,omitempty"`
	// FromLoop is set on a message another loop sent: a turn it wakes
	// answers a loop, which the storm guard counts (ADR-0025, #1971).
	FromLoop bool `json:"from_loop,omitempty"`
	// crashes counts the claude processes that died running this envelope,
	// so a message that joins a batch already being retried is counted from
	// its own first attempt (#1189). The hub's memory only: never stored.
	crashes int
}

// Correction is what a correction's envelope corrects, so the actor can
// apply it to the message's envelope while that one still waits for a turn
// rather than queue a second one (ADR-0055, #811).
type Correction struct {
	Ref  string `json:"ref"`  // the corrected message's reference
	Kind string `json:"kind"` // store.EditEdited or store.EditDeleted
	// Text is, for an edit, the corrected message's envelope text with the
	// new words in place of the old.
	Text string `json:"text,omitempty"`
}

// FileCopy is one kept file to put in a workstation: From is the hub's copy
// on the host, To the path the envelope names.
type FileCopy struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// conversationKey is what the actor batches turns by: the conversation kind,
// plus the channel and the DM chat so distinct channels and DMs never share
// a turn. Ticks and legacy
// queued envelopes key separately from any conversation.
func (env Envelope) conversationKey() string {
	if env.Trigger == store.TriggerTick {
		return "tick"
	}
	if env.Channel != "" {
		return fmt.Sprintf("%s:%s", env.Conversation, env.Channel)
	}
	return fmt.Sprintf("%s:%d", env.Conversation, env.TGChatID)
}

func header(now time.Time, label string) string {
	return fmt.Sprintf("[%s · %s]", label, now.UTC().Format("2006-01-02 15:04 UTC"))
}

// MessageRef renders a message's reply reference — the token a loop reads in
// an envelope header and passes back as reply_to. It is the message's own
// internal id, so it is durable across restarts, distinct for two
// identical-looking messages, and never means "the latest message".
func MessageRef(id int64) string { return fmt.Sprintf("ref:%d", id) }

// ParseMessageRef reads a reference back. It accepts the bare id too, since
// that is what the send tool reports for a message the loop just sent.
func ParseMessageRef(ref string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(ref), "ref:"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// Inbound is one arriving message, as the hub knows it, ready to be
// formatted for the loop.
type Inbound struct {
	Origin       string // store.Origin* constant
	Author       string // display name, no @
	Text         string
	Conversation string // store.Conversation* kind
	// Channel names the channel a group message was said in.
	Channel  string
	FromLoop bool
	TGChatID int64  // source DM chat (0 = none)
	Ref      string // this message's reply reference (MessageRef)
	ReplyTo  string // the reference this message itself replies to
	// EditOf is the reference of the message this one corrects, "" for
	// none, and EditKind whether the person edited or deleted it
	// (ADR-0055). A deletion carries no text.
	EditOf      string
	EditKind    string
	Attachments []Attachment
	// Poll is the ballot the message carries, nil for none (ADR-0041).
	Poll *store.Poll
}

// Attachment is one file a message carries, as the loop is shown it.
type Attachment struct {
	Kind   string // store.AttachmentImage | store.AttachmentFile
	Name   string
	Size   int64
	Width  int
	Height int
	// Path is where the loop can read the file, in its own workstation.
	// Empty when there is no file to read, and NotKept says why: a
	// store.NotKept* reason, or NotKeptRemoved.
	Path    string
	NotKept string
}

// notKeptReasons is how an envelope says why an attachment has no file.
var notKeptReasons = map[string]string{
	store.NotKeptTooLarge:     "over the 20 MB limit",
	store.NotKeptFailed:       "the surface would not hand it over",
	store.NotKeptMissingScope: "the app may not read files; the operator has to add files:read and reinstall it",
	NotKeptRemoved:            "no longer kept",
	NotKeptCloud:              "a cloud loop can't be handed files yet",
}

// attachmentLine is how an envelope shows one attachment: kind, name, what
// the loop can tell about it without opening it, and where to open it.
//
//	[image: shot.png · 1280×720 · 240 KB · /home/loop/.rulo/files/…-shot.png]
//	[file not kept: dump.bin · 34.1 MB · over the 20 MB limit]
func attachmentLine(attachment Attachment) string {
	parts := []string{attachment.Name}
	if attachment.Width > 0 && attachment.Height > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", attachment.Width, attachment.Height))
	}
	parts = append(parts, byteSize(attachment.Size))
	label := attachment.Kind
	if attachment.Path == "" {
		label += " not kept"
		if reason := notKeptReasons[attachment.NotKept]; reason != "" {
			parts = append(parts, reason)
		}
	} else {
		parts = append(parts, attachment.Path)
	}
	return "[" + label + ": " + strings.Join(parts, " · ") + "]"
}

// FilesNotCopiedNote tells a loop which attachment paths in this turn's
// messages hold nothing, because the copy into its workstation failed. ""
// when every copy landed.
func FilesNotCopiedNote(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return "[system note · these attachments could not be copied into your workstation, so their paths below hold nothing: " +
		strings.Join(paths, ", ") + "]"
}

// byteSize renders a size the way a person reads one.
func byteSize(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%d KB", (size+512)>>10)
	default:
		return fmt.Sprintf("%d B", size)
	}
}

// MessageEnvelope formats an inbound chat message for injection.
// The header always names the conversation, so the loop can answer through
// the matching send destination — two web messages must not look alike when
// one is private and one is in a channel (ADR-0026) — and carries the
// message's own reference, which is what a later reply_to must name. A
// reference is never guessed from ordering (ADR-0025): if the loop did not
// read it in a header, it cannot reply to it.
func MessageEnvelope(now time.Time, in Inbound) Envelope {
	// a channel is named as a send names it (ADR-0038, ADR-0068)
	channel := store.ChannelDestination(in.Channel)
	// A private message is the owner's owner_dm unless it came from anyone
	// else, whose conversation is their own dm:<name> (ADR-0049).
	private := store.ConversationOwnerDM
	if store.IsDM(in.Conversation) {
		private = in.Conversation
	}
	var from string
	switch {
	case in.FromLoop:
		from = fmt.Sprintf("message from @%s (loop) · %s", in.Author, channel)
	case in.Origin == store.OriginTelegramGroup:
		from = fmt.Sprintf("message from @%s via telegram · %s", in.Author, channel)
	case in.Origin == store.OriginTelegramDM:
		from = fmt.Sprintf("message from @%s via telegram dm · %s", in.Author, private)
	case in.Origin == store.OriginSlackChannel:
		from = fmt.Sprintf("message from @%s via slack · %s", in.Author, channel)
	case in.Origin == store.OriginSlackDM:
		from = fmt.Sprintf("message from @%s via slack dm · %s", in.Author, private)
	case in.Conversation == store.ConversationControlRoom:
		from = fmt.Sprintf("message from %s via web · control_room", in.Author)
	default:
		from = fmt.Sprintf("message from %s via web · %s", in.Author, channel)
	}
	if in.Ref != "" {
		from += " · " + in.Ref
	}
	if in.EditOf != "" {
		from += " · " + in.EditKind + " " + in.EditOf
	}
	if in.ReplyTo != "" {
		from += " · in reply to " + in.ReplyTo
	}
	text := header(now, from)
	// Attachments come under the header and before the words, which are
	// usually about them: a caption, or "see the screenshot".
	for _, attachment := range in.Attachments {
		text += "\n" + attachmentLine(attachment)
	}
	if in.Text != "" {
		text += "\n\n" + in.Text
	}
	if in.Poll != nil {
		text += "\n\n" + pollBallot(in.Poll)
	}
	env := Envelope{
		Trigger:      store.TriggerMessage,
		Text:         text,
		Conversation: in.Conversation,
		Channel:      in.Channel,
		TGChatID:     in.TGChatID,
		Ref:          in.Ref,
		FromLoop:     in.FromLoop,
	}
	if in.EditOf != "" {
		env.Corrects = &Correction{Ref: in.EditOf, Kind: in.EditKind}
	}
	return env
}

// pollBallot is how a loop is shown a poll's ballot under its question:
// how to vote, then the options numbered, as a vote names them.
//
//	[poll · pick one · closes 2026-10-03 14:00 UTC]
//	1. yes
//	2. no
func pollBallot(poll *store.Poll) string {
	head := "[poll · pick one"
	if poll.Multiple {
		head = "[poll · pick any"
	}
	if poll.ClosesAt != 0 {
		head += " · closes " + time.UnixMilli(poll.ClosesAt).UTC().Format("2006-01-02 15:04 UTC")
	}
	lines := []string{head + "]"}
	for i, option := range poll.Options {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, option))
	}
	return strings.Join(lines, "\n")
}

// clockTrailer tells a loop the next-wake trailer's clock-time form and
// the hub's own time zone, which a time without one means (#1897).
func clockTrailer(loopRecord *store.Loop) string {
	return fmt.Sprintf(`  To wake at a time of day instead, give the time and a time zone:
  [next-wake: 07:00 Europe/Berlin] wakes you the next time it is 07:00
  there, up to a day ahead and never sooner than %s. A time with no zone,
  [next-wake: 07:00], is in the hub's time zone, %s.
`, dur(loopRecord.MinWakeSec), HubZoneName())
}

// WakeProblemEnvelope tells a loop, at its next wake, that the clock-time
// ask its last turn ended with was not woken as written: what was wrong,
// and what the hub used instead, so the loop is never left to guess why
// it woke when it did (#1897).
func WakeProblemEnvelope(now time.Time, problem WakeProblem) Envelope {
	zone := problem.Zone
	if zone == "" {
		zone = HubZoneName()
	}
	asked := "You ended your last turn with [next-wake: " + problem.Asked + "]"
	interval := fmt.Sprintf("so the hub set your next wake to your default interval, %s after that turn, instead.",
		durOf(problem.Interval))
	used := ""
	if !problem.Used.IsZero() {
		used = fmt.Sprintf("%s %s (%s)", problem.Used.Format("2006-01-02 15:04"), zone,
			problem.Used.UTC().Format("15:04 UTC"))
	}
	// One line each: the words around the ask vary too much in length to
	// wrap by hand.
	var body string
	switch problem.Reason {
	case WakeUnknownZone:
		body = fmt.Sprintf("%s, but the hub knows no time zone called %q, %s\n"+
			"Name a zone from the tz database, such as Europe/Berlin, or leave the zone out for the hub's own, %s.",
			asked, problem.Zone, interval, HubZoneName())
	case WakeNoSuchTime:
		body = fmt.Sprintf("%s, which is no time of day, %s\nA time of day runs from 00:00 to 23:59.", asked, interval)
	case WakeSkippedTime:
		body = fmt.Sprintf("%s, but the clocks in %s skip that time on that day, so the hub set your next wake to %s instead.",
			asked, zone, used)
	default: // WakeTooSoon
		body = fmt.Sprintf("%s, which was nearer than your shortest wake, %s, so the hub set your next wake to %s instead.",
			asked, durOf(problem.Shortest), used)
	}
	return Envelope{Trigger: store.TriggerTick, Text: header(now, "your next-wake") + "\n\n" + body}
}

// TickEnvelope formats a scheduler tick. It reminds the loop of both
// trailers, next-wake and doing, because the tick is what a loop reads
// every wake, long after the system prompt that explains them (#1514).
func TickEnvelope(now time.Time, loopRecord *store.Loop) Envelope {
	ts := now.UTC().Format("2006-01-02 15:04 UTC")
	if loopRecord.Pacing == store.PacingSelf {
		head := fmt.Sprintf("[tick · %s · self-paced]", ts)
		body := fmt.Sprintf(`Continue working toward your mission. If nothing needs doing right now, reply
with a one-line status note. Remember: you schedule yourself — end your reply
with [next-wake: ...] (allowed range: %s–%s, or a time of day such as
07:00 Europe/Berlin), and a [doing: ...] line saying what you are working on.`, dur(loopRecord.MinWakeSec), dur(loopRecord.MaxWakeSec))
		return Envelope{Trigger: store.TriggerTick, Text: head + "\n\n" + body}
	}
	head := fmt.Sprintf("[tick · %s · interval %s]", ts, dur(loopRecord.TickIntervalSec))
	body := fmt.Sprintf(`Continue working toward your mission. If nothing needs doing right now, reply
with a one-line status note. You may schedule your next wake by ending your
reply with a trailer like [next-wake: 45m] (allowed range: %s–%s, or a
time of day such as 07:00 Europe/Berlin), and a [doing: ...] line saying
what you are working on.`, dur(loopRecord.MinWakeSec), dur(loopRecord.MaxWakeSec))
	return Envelope{Trigger: store.TriggerTick, Text: head + "\n\n" + body}
}

// maxSendFailuresTold caps how many lost messages one note names. An outage
// can lose a whole turn's worth of sends, and a loop that has to read twenty
// of them before it reaches the work of its wake is worse off than one told
// the shape of the problem. The rest are counted, not listed, and all of
// them are marked told: the loop has been given the news, and the control
// room holds the full record.
const maxSendFailuresTold = 5

// maxLostExcerpt is how much of a lost message the note quotes: enough to
// recognise which one it was, not the message over again — and the note
// repeats while the failure is unresolved, so it stays short (#561).
const maxLostExcerpt = 60

// SendFailureEnvelope tells a loop which of its own messages never arrived.
//
// A send is immediate (ADR-0026) and its outcome lands after the turn that
// made it has ended, so a loop that DMs someone and hears nothing cannot
// tell "they are busy" from "it never got there", and will not resend
// (#154). This is the news, at the loop's next turn, ahead of that turn's
// own envelopes: a loop should know what it failed to say before it decides
// what to say next.
//
// Each line carries the reference, so a resend or a dismissal is a
// deliberate act the loop can take against a message it can name; the age,
// because words worth saying an hour ago may not be now; and the reason,
// because "blocked by the recipient" and "the API timed out" call for
// different answers. Nothing is resent automatically: the hub does not
// decide that words are still worth saying minutes later. A failure the
// loop neither resends nor dismisses is listed again at its next two turns,
// marked as a reminder, and then left to the operator (#561).
func SendFailureEnvelope(now time.Time, failures []*store.Message) Envelope {
	shown := failures
	if len(shown) > maxSendFailuresTold {
		shown = shown[:maxSendFailuresTold]
	}
	var text strings.Builder
	// "1 of your messages", not "1 of your message": the partitive takes the
	// plural whatever the count, because it names the set being counted.
	fmt.Fprintf(&text, "[system note · %d of your messages never arrived · %s]\n\n",
		len(failures), now.UTC().Format("2006-01-02 15:04 UTC"))
	text.WriteString(`These sends were retried and then given up on, so nobody read them. They are
not sent again unless you send them again. Deal with each one: if it is still
worth saying, say it once more to the destination named, passing its reference
as send_message's "resends"; if it no longer is, send_message with "dismiss"
set to its reference, its destination and no text; or leave it for the
operator. One you neither resend nor dismiss is listed again at your next two
turns, marked as a reminder, and then left to the operator.

`)
	for _, message := range shown {
		fmt.Fprintf(&text, "- %s to %s, %s%s: %s\n  %q\n",
			MessageRef(message.ID), destinationOf(message), failedAgo(now, message.SendFailedAt), reminderOf(message),
			reasonOf(message), truncate(strings.TrimSpace(message.Text), maxLostExcerpt))
	}
	if rest := len(failures) - len(shown); rest > 0 {
		fmt.Fprintf(&text, "- and %d more, which the control room lists in full\n", rest)
	}
	return Envelope{Trigger: store.TriggerTick, Text: strings.TrimRight(text.String(), "\n")}
}

// failedAgo is how long ago a send was given up on, at the grain a loop
// weighs it by: minutes within the hour, hours within two days, then days.
func failedAgo(now time.Time, failedAt int64) string {
	age := now.Sub(time.UnixMilli(failedAt))
	switch {
	case age < time.Minute:
		return "just now"
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age/time.Minute))
	case age < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(age/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(age/(24*time.Hour)))
	}
}

// reminderOf marks a line the loop has been told before, and says when the
// reminders end: the last one is the loop's last turn to act before the
// failure is left to the operator.
func reminderOf(message *store.Message) string {
	switch reminder := message.SendFailureTellings; {
	case reminder == 0:
		return ""
	case reminder >= store.SendFailureTellings-1:
		return ", last reminder"
	default:
		return fmt.Sprintf(", reminder %d of %d", reminder, store.SendFailureTellings-1)
	}
}

// OwnerAnswerWake is the envelope that wakes a loop for its owner's
// reaction to its message, or vote in its poll, in their private
// conversation (ADR-0040, ADR-0041). It carries no words of its own: what
// wakes the loop is the answer, and the answer is told the way every other
// one is, in the notes ahead of the turn. It batches with the owner's
// messages, as a message from them would. The actor drops it when no note
// is left to tell.
func OwnerAnswerWake(tgChatID int64) Envelope {
	return Envelope{Trigger: store.TriggerMessage, Conversation: store.ConversationOwnerDM, TGChatID: tgChatID}
}

// SendFailedWake is the envelope that wakes a loop once when a send_failed
// problem opens with it (#1144). It carries no words of its own: the
// failures are told the way they always are, in the note ahead of the turn
// (#154). The actor drops it when no failure is left to tell, and a queue
// that keeps one tick keeps a tick with words over it (latestTickOnly).
func SendFailedWake() Envelope { return Envelope{Trigger: store.TriggerTick} }

// EgressDecidedWake is the envelope that wakes a loop for a decision on a
// host it asked for (ADR-0028). It carries no words of its own: the outcome
// is told in the note ahead of the turn. It is an admin's answer, so it
// waits out a pause or a cap as a message does. The actor drops it when no
// outcome is left to tell.
func EgressDecidedWake() Envelope { return Envelope{Trigger: store.TriggerMessage} }

// wakeOnly reports whether an envelope is a wake with no words of its own.
func (env Envelope) wakeOnly() bool { return env.Text == "" }

// ToldReaction is one reaction to a loop's message, as the loop is told of
// it.
type ToldReaction struct {
	Reactor string
	Emoji   string
	// Message is the message reacted to.
	Message *store.Message
}

// maxReactionsTold caps how many reactions one note lists; the rest are
// counted. A busy room can pile up reactions while a loop sleeps, and they
// are acknowledgements, not work.
const maxReactionsTold = 10

// maxReactedExcerpt is how much of the reacted-to message a line quotes:
// enough to recognise it.
const maxReactedExcerpt = 80

// ReactionsEnvelope tells a loop who reacted to its messages since it was
// last told (ADR-0040), one line each, ahead of its turn. A reaction never
// wakes a loop by itself, except its owner's in owner_dm, so this rides
// with whatever turn comes next. It says that a reaction asks for nothing:
// answering a 👍 with words is the message the reaction saved.
func ReactionsEnvelope(now time.Time, reactions []ToldReaction) Envelope {
	shown := reactions
	if len(shown) > maxReactionsTold {
		shown = shown[:maxReactionsTold]
	}
	var text strings.Builder
	text.WriteString(header(now, "reactions to your messages"))
	text.WriteString("\nA reaction asks for no answer; reply only if it changes what you do.\n")
	for _, reaction := range shown {
		fmt.Fprintf(&text, "\n- %s reacted %s to your %s in %s: %q", reaction.Reactor, reaction.Emoji,
			MessageRef(reaction.Message.ID), reaction.Message.Destination(),
			truncate(strings.TrimSpace(reaction.Message.Text), maxReactedExcerpt))
	}
	if rest := len(reactions) - len(shown); rest > 0 {
		fmt.Fprintf(&text, "\n- and %d more", rest)
	}
	return Envelope{Trigger: store.TriggerTick, Text: text.String()}
}

// EgressReach is whether an allowed host is open to the loop that asked.
type EgressReach int

const (
	// EgressOpen: the proxy lets the loop through.
	EgressOpen EgressReach = iota
	// EgressNotApplied: the host is on a list the proxy hasn't taken.
	EgressNotApplied
	// EgressDelisted: the host was allowed, and is on no list of the
	// loop's any more.
	EgressDelisted
)

// ToldEgress is what came of one host a loop asked for, as the loop is told
// of it.
type ToldEgress struct {
	store.EgressOutcome
	// Reach is what an allowed host is worth now.
	Reach EgressReach
}

// EgressEnvelope tells a loop what came of the hosts it asked for since it
// was last told (ADR-0028), one line each, ahead of its turn. An allow or a
// reject wakes the loop for it (EgressDecidedWake); a withdrawal rides with
// whatever turn comes next. Every outcome is told, uncapped: the loop waits
// on each, and may have few pending.
func EgressEnvelope(now time.Time, outcomes []ToldEgress) Envelope {
	var text strings.Builder
	text.WriteString(header(now, "your egress requests"))
	text.WriteString("\nWhat came of the hosts you asked for with request_egress_host:\n")
	for _, outcome := range outcomes {
		fmt.Fprintf(&text, "\n- %s: ", outcome.Host)
		switch outcome.State {
		case store.EgressRequestAllowed:
			fmt.Fprintf(&text, "allowed by %s", outcome.By)
			switch outcome.Reach {
			case EgressOpen:
				text.WriteString(". It is open now.")
			case EgressNotApplied:
				text.WriteString(", but the egress proxy has not taken it yet, so it may still answer 403. " +
					"The hub hands it over again at your next wake.")
			case EgressDelisted:
				text.WriteString(", but taken off the allowlist since. Ask again if you still need it.")
			}
		case store.EgressRequestRejected:
			fmt.Fprintf(&text, "rejected by %s", outcome.By)
			if outcome.Note != "" {
				fmt.Fprintf(&text, ", with the note %q", outcome.Note)
			}
			text.WriteString(". Don't ask for it again: do without it, or tell your owner if you can't.")
		case store.EgressRequestWithdrawn:
			text.WriteString("withdrawn, because you changed team. Ask again if you still need it.")
		}
	}
	return Envelope{Trigger: store.TriggerTick, Text: text.String()}
}

// ToldVote is one voter's current choice in a loop's poll, as the loop is
// told of it.
type ToldVote struct {
	Voter string
	// Choice is the indexes of the options picked; empty once taken back.
	Choice  []int
	Poll    *store.Poll
	Message *store.Message
}

// ToldClose is a loop's poll that has closed, with every vote in it, as
// the loop is told the result.
type ToldClose struct {
	Poll    *store.Poll
	Message *store.Message
	Votes   []*store.Vote
}

// maxVotesTold caps how many votes one note lists; the rest are counted,
// as reactions are. A close is always told whole: it is the result.
const maxVotesTold = 10

// PollsEnvelope tells a loop how its polls stand since it was last told
// (ADR-0041): one line per voter whose choice changed, as it now stands,
// and the result of each poll that closed. Neither wakes a loop by
// itself, except its owner's vote in owner_dm, so this rides with whatever
// turn comes next.
func PollsEnvelope(now time.Time, votes []ToldVote, closes []ToldClose) Envelope {
	var text strings.Builder
	text.WriteString(header(now, "your polls"))
	text.WriteString("\nA vote asks for no answer; reply only if it changes what you do.\n")
	shown := votes
	if len(shown) > maxVotesTold {
		shown = shown[:maxVotesTold]
	}
	for _, vote := range shown {
		if len(vote.Choice) == 0 {
			fmt.Fprintf(&text, "\n- %s took back their vote in %s", vote.Voter, pollNamed(vote.Message))
			continue
		}
		fmt.Fprintf(&text, "\n- %s chose %s in %s", vote.Voter, optionsNamed(vote.Poll, vote.Choice), pollNamed(vote.Message))
	}
	if rest := len(votes) - len(shown); rest > 0 {
		fmt.Fprintf(&text, "\n- and %d more", rest)
	}
	for _, closed := range closes {
		fmt.Fprintf(&text, "\n- %s has closed. The result:", pollNamed(closed.Message))
		for i, option := range closed.Poll.Options {
			var voters []string
			for _, vote := range closed.Votes {
				if slices.Contains(vote.Choice, i) {
					voters = append(voters, vote.Voter)
				}
			}
			fmt.Fprintf(&text, "\n  %d. %s: %d", i+1, option, len(voters))
			if len(voters) > 0 {
				fmt.Fprintf(&text, " (%s)", strings.Join(voters, ", "))
			}
		}
	}
	return Envelope{Trigger: store.TriggerTick, Text: text.String()}
}

// pollNamed names a loop's poll in a line: its reference, where it was
// asked, and enough of its question to recognise it.
func pollNamed(message *store.Message) string {
	return fmt.Sprintf("your poll %s in %s, %q", MessageRef(message.ID), message.Destination(),
		truncate(strings.TrimSpace(message.Text), maxReactedExcerpt))
}

// optionsNamed is a choice as the loop was shown the options: by number
// and text.
func optionsNamed(poll *store.Poll, choice []int) string {
	named := make([]string, 0, len(choice))
	for _, i := range choice {
		if i >= 0 && i < len(poll.Options) {
			named = append(named, fmt.Sprintf("%d. %s", i+1, poll.Options[i]))
		}
	}
	return strings.Join(named, ", ")
}

// destinationOf names where a lost message was going in the words a loop
// sends with — the send_message destination, not a chat id, so the loop can
// act on it without translating.
func destinationOf(message *store.Message) string {
	switch message.Conversation {
	case store.ConversationOwnerDM:
		return "owner_dm"
	case store.ConversationGroup, store.ConversationControlRoom:
		return message.Destination()
	default:
		return "an unknown destination"
	}
}

// reasonOf is why the send was given up on, as the surface said it. Raw
// rather than interpreted: a loop reads the difference between "chat not
// found" and a timeout better than a category we invent would let it.
func reasonOf(message *store.Message) string {
	if reason := strings.TrimSpace(message.SendError); reason != "" {
		return truncate(reason, 200)
	}
	return "no reason recorded"
}

// RotationEnvelope is the last turn of a session about to be rotated: it asks
// the loop for the handoff note its successor starts from (ADR-0022). It
// opens with why this rotation is happening, because a note written under
// "my context is full" is a different note from one written under "my
// mission changed", and the loop cannot tell which it is otherwise.
func RotationEnvelope(now time.Time, reason string) Envelope {
	head := header(now, "context rotation")
	var cause string
	switch reason {
	case store.RotationReasonOperator:
		cause = `The operator asked for a fresh context, so this session ends here and a
fresh session continues your work.`
	case store.RotationReasonMission:
		cause = `The operator rewrote your mission, so this session ends here and a fresh
session continues your work under the new mission, which you have not seen.
Say in your note where each piece of work stands, so your successor can
judge it against the new mission.`
	case store.RotationReasonConnection:
		cause = `The operator replaced a credential you hold, so this session ends here and a
fresh session continues your work with the new one. Leave every credential
value out of your note.`
	case store.RotationReasonRevoke:
		cause = `The operator revoked a credential you held, so this session ends here and a
fresh session continues your work without it. Leave every credential value out
of your note.`
	case store.RotationReasonRehome:
		cause = `The operator is moving you off this machine into your own docker
workstation, so this session ends here and a fresh session continues your work
there. Your bots, channels, history and auto-memory go with you; this machine's
files, tools and logins do not, and your workspace here is left behind. Before
you write the note, commit and push any work you want to keep. Say in your note
which repositories and branches you work in, so your successor can clone them.`
	default:
		cause = `Your context window is filling up, so this session ends here and a fresh
session continues your work.`
	}
	body := cause + `
Reply with a handoff note for your successor — it is the only conversational
memory that carries across. Cover: work in progress and its exact state,
decisions made and why, and what to do next.
Your mission and operating instructions reach the new session automatically;
do not restate them, and do not include a [next-wake] trailer.`
	return Envelope{Trigger: store.TriggerRotation, Text: head + "\n\n" + body}
}

// maxHandoffNote caps what a rotation carries into the fresh session, so one
// runaway reply cannot seed the new context with the bulk of the old one.
const maxHandoffNote = 4000

// SessionLostPreamble is prepended to the first envelope of a fresh session
// after a failed resume.
func SessionLostPreamble(loopRecord *store.Loop, recentTurns []string) string {
	var text strings.Builder
	text.WriteString("[system note · your previous session could not be resumed; this is a fresh session]\n\n")
	fmt.Fprintf(&text, "Your mission (restated): %s\n", strings.TrimSpace(loopRecord.Mission))
	writeRecentReplies(&text, recentTurns)
	return text.String()
}

// RotationPreamble opens the fresh session after a deliberate context
// rotation, carrying the note the previous session wrote on its way out.
// After a mission change it says so: the successor starts under a mission
// its predecessor never ran, and the note was written against the old one.
// After a rehome it says so too: the paths and tools the note names were the
// old machine's.
func RotationPreamble(loopRecord *store.Loop, reason, note string, recentTurns []string) string {
	var text strings.Builder
	noteFrom := "Handoff note from your previous session:"
	switch reason {
	case store.RotationReasonMission:
		text.WriteString("[system note · your mission was changed and your context rotated; this fresh session continues your work under the new mission]\n\n")
		noteFrom = "Handoff note from your previous session, written under your previous mission:"
	case store.RotationReasonRehome:
		text.WriteString("[system note · you were moved into your own docker workstation; this fresh session continues your work there, and the machine your previous session ran on is out of reach]\n\n")
		noteFrom = "Handoff note from your previous session, written on that machine:"
	default:
		text.WriteString("[system note · your context was rotated; this fresh session continues your work]\n\n")
	}
	fmt.Fprintf(&text, "Your mission (restated): %s\n", strings.TrimSpace(loopRecord.Mission))
	fmt.Fprintf(&text, "%s\n%s\n", noteFrom, truncate(strings.TrimSpace(note), maxHandoffNote))
	writeRecentReplies(&text, recentTurns)
	return text.String()
}

func writeRecentReplies(text *strings.Builder, recentTurns []string) {
	if len(recentTurns) == 0 {
		return
	}
	text.WriteString("Recent context (your latest replies, oldest first):\n")
	for _, reply := range recentTurns {
		reply = truncate(strings.TrimSpace(reply), 500)
		fmt.Fprintf(text, "- %s\n", strings.ReplaceAll(reply, "\n", " "))
	}
}

func dur(sec int) string {
	duration := time.Duration(sec) * time.Second
	switch {
	case duration >= time.Hour && duration%time.Hour == 0:
		return fmt.Sprintf("%dh", int(duration.Hours()))
	case duration >= time.Minute && duration%time.Minute == 0:
		return fmt.Sprintf("%dm", int(duration.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(duration.Seconds()))
	}
}

// CloudCheckMessage is the one message a cloud loop's setup check starts its
// session with (#1182). The check passes when the session reaches the hub,
// before the model reads a word, so the message asks nothing of it: the
// session is not the loop's, has no tool of the hub's and no mission, and
// should spend as little as it can.
const CloudCheckMessage = "Rulo is checking that this environment reaches its hub. Nothing is " +
	"asked of you: reply with the single word ok, run no tool, and end your turn."

// backgroundCommands is what outlives a turn on a loop whose claude process
// runs on the hub's side: the hub holds the process open while a background
// command runs, so the command's exit wakes the loop, within bounds the
// loop is told of when they end it (#1709). A cloud loop's process idles
// with its machine, so its WORKSPACE says so instead.
func backgroundCommands() string {
	return fmt.Sprintf(`A command you start in the background keeps running after your turn ends,
for up to %s after your last wake that was not a command's exit, and its
exit wakes you with a task notification. A pause, a cap, a hub restart
or the end of those %s ends it, and your next wake says so. A process
you detach yourself survives all of those, but its exit wakes nobody:
set your next-wake for when it should be done.

`, durOf(backgroundHold), durOf(backgroundHold))
}

// BackgroundEndedNote tells a loop the hub ended background commands it
// left running, and why, at the wake after (#1709): their exits will never
// wake it, so what it waited on has to be looked at or run again.
func BackgroundEndedNote(count int, endedBy string, hold time.Duration) string {
	commands, ran, exits := "a background command", "it ran", "Its exit"
	if count > 1 {
		commands, ran, exits = fmt.Sprintf("%d background commands", count), "they ran", "Their exits"
	}
	var why string
	switch endedBy {
	case store.BackgroundEndedHold:
		why = fmt.Sprintf("%s passed since your last wake that was not a command's exit, while %s", durOf(hold), ran)
	case store.BackgroundEndedPause:
		why = "you were paused, killed or switched off"
	case store.BackgroundEndedCap:
		why = "a cap took hold, and no turn may start until it lifts"
	case store.BackgroundEndedRestart:
		why = "the hub restarted"
	default:
		why = "your claude process ended (a crash, a changed connection or a context rotation)"
	}
	return fmt.Sprintf("[system note · the hub ended %s you left running, because %s. %s will not wake you: check on what you were waiting for, or start it again]", commands, why, exits)
}

func durOf(duration time.Duration) string { return dur(int(duration / time.Second)) }
