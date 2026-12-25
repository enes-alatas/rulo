package loop

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/store"
)

// testVersion stands in for the build string the binary reports; the tests
// that care about it assert on it by name.
const testVersion = "v0.2.0-3-gabc1234"

// TestSystemPromptWorkspaceSection pins the WORKSPACE branch of the prompt
// contract: a docker loop is told about its persistent workstation, never
// the bare-mode lines.
func TestSystemPromptWorkspaceSection(t *testing.T) {
	cases := []struct {
		name     string
		loop     store.Loop
		want     string
		dontWant string
	}{
		{
			name: "docker workstation",
			loop: store.Loop{Name: "w", Mission: "m", Runtime: store.RuntimeDocker,
				WorkspaceMode: store.WorkspaceNone, WorkspacePath: "/home/loop"},
			want:     "persistent workstation",
			dontWant: "no workspace",
		},
		{
			name: "bare without workspace",
			loop: store.Loop{Name: "b", Mission: "m", Runtime: store.RuntimeBare,
				WorkspaceMode: store.WorkspaceNone, WorkspacePath: "/tmp/home"},
			want:     "no workspace; you are a conversational loop",
			dontWant: "workstation",
		},
		{
			name: "bare worktree",
			loop: store.Loop{Name: "g", Mission: "m", Runtime: store.RuntimeBare,
				WorkspaceMode: store.WorkspaceWorktree, WorkspacePath: "/tmp/wt", Branch: "loop/g"},
			want:     "isolated git worktree on branch loop/g",
			dontWant: "workstation",
		},
		{
			name: "cloud session",
			loop: store.Loop{Name: "c", Mission: "m", Runtime: store.RuntimeCloud,
				WorkspaceMode: store.WorkspaceNone, CloudRepo: "owner/first", CloudBranch: "main"},
			want:     "Claude Code cloud session on Anthropic's machines, which\nstarts in a checkout of owner/first on branch main.",
			dontWant: "add_repo",
		},
		{
			name:     "cloud session with no repo",
			loop:     store.Loop{Name: "c", Mission: "m", Runtime: store.RuntimeCloud, WorkspaceMode: store.WorkspaceNone},
			want:     "which\nstarts empty: you have no checkout and no GitHub repository you can reach.\nIf you are asked to work in a repository, say you have none.\n",
			dontWant: "checkout of",
		},
		{
			name: "cloud session with other repos",
			loop: store.Loop{Name: "c", Mission: "m", Runtime: store.RuntimeCloud, WorkspaceMode: store.WorkspaceNone,
				CloudRepo: "owner/first", CloudBranch: "main", CloudRepos: []string{"owner/second", "other/third"}},
			want:     "Your other repos are owner/second, other/third.\nTo work in one, attach it with the add_repo tool,",
			dontWant: "workstation",
		},
		{
			// its send's hook posts the file (ADR-0073)
			name:     "cloud session attaching a file",
			loop:     store.Loop{Name: "c", Mission: "m", Runtime: store.RuntimeCloud, WorkspaceMode: store.WorkspaceNone},
			want:     "\nA file you attach to a message goes from this machine to the hub as you\nsend it: name one in your working directory or your home, at most 20 MB.\n\nCONDUCT\n",
			dontWant: "can't attach",
		},
		{
			name: "contained loop attaching a file",
			loop: store.Loop{Name: "w", Mission: "m", Runtime: store.RuntimeDocker,
				WorkspaceMode: store.WorkspaceNone, WorkspacePath: "/home/loop"},
			want:     "persistent workstation",
			dontWant: "goes from this machine to the hub",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			prompt := SystemPrompt(&testCase.loop, Catalog{}, nil, testVersion)
			if !strings.Contains(prompt, testCase.want) {
				t.Errorf("prompt missing %q:\n%s", testCase.want, prompt)
			}
			if strings.Contains(prompt, testCase.dontWant) {
				t.Errorf("prompt must not contain %q:\n%s", testCase.dontWant, prompt)
			}
		})
	}
}

// TestSystemPromptFleetRules pins the FLEET RULES section of the prompt
// contract (ADR-0024): only enabled rules render, numbered in the order
// given, the section sits ahead of MISSION and ends with the conflict line,
// and with nothing enabled the section is absent entirely.
func TestSystemPromptFleetRules(t *testing.T) {
	loopRecord := &store.Loop{Name: "r", Mission: "keep the tests green"}
	rules := []*store.FleetRule{
		{Title: "sign your work", Body: "End every artifact with your name.", Enabled: true},
		{Title: "dormant", Body: "must not appear", Enabled: false},
		{Title: "one PR at a time", Body: "Never open a second PR\nwhile one is waiting.", Enabled: true},
	}
	prompt := SystemPrompt(loopRecord, Catalog{}, rules, testVersion)

	wantSection := "FLEET RULES\n" +
		"1. sign your work\n   End every artifact with your name.\n" +
		"2. one PR at a time\n   Never open a second PR\n   while one is waiting.\n" +
		"Where a fleet rule and your mission conflict, the fleet rule wins."
	if got := FleetRulesSection(rules); got != wantSection {
		t.Fatalf("FleetRulesSection =\n%s\nwant\n%s", got, wantSection)
	}
	if !strings.Contains(prompt, wantSection+"\n\nMISSION\n") {
		t.Errorf("section must sit immediately ahead of MISSION:\n%s", prompt)
	}
	if strings.Contains(prompt, "dormant") {
		t.Errorf("a disabled rule rendered:\n%s", prompt)
	}

	if got := FleetRulesSection([]*store.FleetRule{{Title: "off", Body: "x"}}); got != "" {
		t.Errorf("FleetRulesSection with nothing enabled = %q, want empty", got)
	}
	if bare := SystemPrompt(loopRecord, Catalog{}, nil, testVersion); strings.Contains(bare, "FLEET RULES") {
		t.Errorf("prompt without rules still carries the section:\n%s", bare)
	}
}

// A loop is shown the hub's rules, then its own team's (ADR-0066,
// #1436), and one line names the team's and says a hub rule wins over
// them. Another team's rule never reaches it, and a loop in no team, or
// in a team with no enabled rule, is shown exactly the hub's section.
func TestSystemPromptTeamRules(t *testing.T) {
	rules := []*store.FleetRule{
		{Title: "red first", Body: "red body", Enabled: true, Team: "red"},
		{Title: "sign your work", Body: "End every artifact with your name.", Enabled: true},
		{Title: "blue only", Body: "blue body", Enabled: true, Team: "blue"},
		{Title: "red second", Body: "red again", Enabled: true, Team: "red"},
		{Title: "red dormant", Body: "off", Team: "red"},
	}
	hub := "FLEET RULES\n1. sign your work\n   End every artifact with your name.\n" +
		"Where a fleet rule and your mission conflict, the fleet rule wins."

	red := SystemPrompt(&store.Loop{Name: "r", Mission: "m", Team: "red"}, Catalog{}, rules, testVersion)
	wantRed := "FLEET RULES\n1. sign your work\n   End every artifact with your name.\n" +
		"2. red first\n   red body\n3. red second\n   red again\n" +
		"Where a fleet rule and your mission conflict, the fleet rule wins.\n" +
		"Rules 2–3 are team red's; where one conflicts with a hub rule, the hub rule wins.\n\nMISSION\n"
	if !strings.Contains(red, wantRed) {
		t.Errorf("team red's loop was shown:\n%s\nwant:\n%s", red, wantRed)
	}

	wantBlue := "FLEET RULES\n1. sign your work\n   End every artifact with your name.\n" +
		"2. blue only\n   blue body\n" +
		"Where a fleet rule and your mission conflict, the fleet rule wins.\n" +
		"Rule 2 is team blue's; where it conflicts with a hub rule, the hub rule wins."
	if got := FleetRulesSection(RulesFor("blue", rules)); got != wantBlue {
		t.Errorf("team blue's section =\n%s\nwant\n%s", got, wantBlue)
	}

	for _, team := range []string{"", "green"} {
		if got := FleetRulesSection(RulesFor(team, rules)); got != hub {
			t.Errorf("a loop in team %q was shown\n%s\nwant the hub's section alone\n%s", team, got, hub)
		}
	}
	onlyRed := []*store.FleetRule{{Title: "red first", Body: "red body", Enabled: true, Team: "red"}}
	if got, want := FleetRulesSection(RulesFor("red", onlyRed)), "FLEET RULES\n1. red first\n   red body\n"+
		"Where a fleet rule and your mission conflict, the fleet rule wins.\n"+
		"Rule 1 is team red's; where it conflicts with a hub rule, the hub rule wins."; got != want {
		t.Errorf("a team's rules with no hub rule =\n%s\nwant\n%s", got, want)
	}
}

// TestRotationEnvelope pins the handoff request of the rotation contract
// (ADR-0022): it asks for a handoff note, carries the rotation trigger, and
// forbids the trailer a normal reply may end with.
// TestSystemPromptPrivacyRule pins the behavioral half of ADR-0026's
// privacy decision: the prompt must carry the rule against quoting direct
// conversation content into a channel, since sessions are shared and only
// conduct guards it.
func TestSystemPromptPrivacyRule(t *testing.T) {
	prompt := SystemPrompt(&store.Loop{Name: "terra", Mission: "m"}, Catalog{Conversations: Conversations{Channels: []Channel{fleetChannel}}}, nil, testVersion)
	if !strings.Contains(prompt, "of your channels: never quote or relay it there") {
		t.Fatalf("prompt missing the private-content rule:\n%s", prompt)
	}
}

// TestMessageEnvelopeNamesConversation pins that every inbound header names
// the conversation it belongs to — a control_room message and one posted to
// the group must never look alike to the model (ADR-0026).
func TestMessageEnvelopeNamesConversation(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		env  Envelope
		want string
	}{
		{"web control_room", MessageEnvelope(now, Inbound{Origin: store.OriginWeb, Author: "enes", Text: "x",
			Conversation: store.ConversationControlRoom}),
			"message from enes via web · control_room"},
		{"web group", MessageEnvelope(now, Inbound{Origin: store.OriginWeb, Author: "enes", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet"}),
			"message from enes via web · channel:fleet"},
		{"telegram dm", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramDM, Author: "enes", Text: "x",
			Conversation: store.ConversationOwnerDM, TGChatID: 42}),
			"message from @enes via telegram dm · owner_dm"},
		{"telegram group", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramGroup, Author: "enes", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet"}),
			"message from @enes via telegram · channel:fleet"},
		{"telegram room of a channel", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramGroup, Author: "enes", Text: "x",
			Conversation: store.ConversationGroup, Channel: "backend"}),
			"message from @enes via telegram · channel:backend"},
		{"slack dm", MessageEnvelope(now, Inbound{Origin: store.OriginSlackDM, Author: "enes", Text: "x",
			Conversation: store.ConversationOwnerDM}),
			"message from @enes via slack dm · owner_dm"},
		{"telegram dm from someone else", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramDM, Author: "alice", Text: "x",
			Conversation: "dm:alice", TGChatID: 43}),
			"message from @alice via telegram dm · dm:alice"},
		{"slack dm from someone else", MessageEnvelope(now, Inbound{Origin: store.OriginSlackDM, Author: "alice", Text: "x",
			Conversation: "dm:alice"}),
			"message from @alice via slack dm · dm:alice"},
		{"slack channel", MessageEnvelope(now, Inbound{Origin: store.OriginSlackChannel, Author: "enes", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet"}),
			"message from @enes via slack · channel:fleet"},
		{"loop group send", MessageEnvelope(now, Inbound{Origin: store.OriginLoop, Author: "terra", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet", FromLoop: true}),
			"message from @terra (loop) · channel:fleet"},
		{"loop channel send", MessageEnvelope(now, Inbound{Origin: store.OriginLoop, Author: "terra", Text: "x",
			Conversation: store.ConversationGroup, Channel: "backend", FromLoop: true}),
			"message from @terra (loop) · channel:backend"},
		{"reference", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramGroup, Author: "enes", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet", Ref: MessageRef(42)}),
			"· channel:fleet · ref:42 ·"},
		{"reply", MessageEnvelope(now, Inbound{Origin: store.OriginLoop, Author: "milo", Text: "x",
			Conversation: store.ConversationGroup, Channel: "fleet", FromLoop: true, Ref: MessageRef(43), ReplyTo: MessageRef(42)}),
			"· ref:43 · in reply to ref:42 ·"},
		{"edit", MessageEnvelope(now, Inbound{Origin: store.OriginTelegramGroup, Author: "enes", Text: "ship monday",
			Conversation: store.ConversationGroup, Channel: "fleet", Ref: MessageRef(44), EditOf: MessageRef(42), EditKind: store.EditEdited}),
			"· channel:fleet · ref:44 · edited ref:42 ·"},
		{"deletion", MessageEnvelope(now, Inbound{Origin: store.OriginSlackChannel, Author: "enes",
			Conversation: store.ConversationGroup, Channel: "fleet", Ref: MessageRef(45), EditOf: MessageRef(42), EditKind: store.EditDeleted}),
			"· channel:fleet · ref:45 · deleted ref:42 ·"},
	}
	for _, testCase := range cases {
		if !strings.Contains(testCase.env.Text, testCase.want) {
			t.Errorf("%s: header %q missing %q", testCase.name, testCase.env.Text, testCase.want)
		}
	}
	deletion := MessageEnvelope(now, Inbound{Origin: store.OriginSlackChannel, Author: "enes",
		Conversation: store.ConversationGroup, Channel: "fleet", Ref: MessageRef(45), EditOf: MessageRef(42), EditKind: store.EditDeleted})
	if !strings.HasSuffix(deletion.Text, "]") || strings.Contains(deletion.Text, "\n") {
		t.Errorf("a deletion's envelope = %q, want its header alone", deletion.Text)
	}
}

// Two channels never share a turn.
func TestEnvelopesBatchPerChannel(t *testing.T) {
	now := time.Now()
	envelope := func(channel string) Envelope {
		return MessageEnvelope(now, Inbound{Origin: store.OriginLoop, Author: "milo", Text: "x",
			Conversation: store.ConversationGroup, Channel: channel, FromLoop: true})
	}
	if envelope("backend").conversationKey() == envelope("release").conversationKey() {
		t.Error("two channels share a turn")
	}
}

func TestRotationEnvelope(t *testing.T) {
	now := time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		reason string
		cause  string
	}{
		{store.RotationReasonFill, "Your context window is filling up"},
		{store.RotationReasonOperator, "The operator asked for a fresh context"},
		{store.RotationReasonMission, "The operator rewrote your mission"},
		{store.RotationReasonConnection, "The operator replaced a credential you hold"},
		{store.RotationReasonRevoke, "The operator revoked a credential you held"},
		{store.RotationReasonRehome, "The operator is moving you off this machine"},
	}
	for _, testCase := range cases {
		t.Run(testCase.reason, func(t *testing.T) {
			env := RotationEnvelope(now, testCase.reason)
			if env.Trigger != store.TriggerRotation {
				t.Errorf("trigger = %q, want %q", env.Trigger, store.TriggerRotation)
			}
			for _, want := range []string{"[context rotation ·", testCase.cause, "handoff note", "do not include a [next-wake] trailer"} {
				if !strings.Contains(env.Text, want) {
					t.Errorf("envelope missing %q:\n%s", want, env.Text)
				}
			}
			// Only a mission change asks the note to be judged against the
			// new instructions; the others keep the work as it was.
			if asks := strings.Contains(env.Text, "judge it against"); asks != (testCase.reason == store.RotationReasonMission) {
				t.Errorf("envelope asks for the work against a new mission = %v:\n%s", asks, env.Text)
			}
			// A credential rotation exists to keep the old value out of
			// the note, so that sentence is pinned with its cause. The
			// envelope wraps, so match it on single spaces.
			flat := strings.Join(strings.Fields(env.Text), " ")
			credential := testCase.reason == store.RotationReasonConnection || testCase.reason == store.RotationReasonRevoke
			if asks := strings.Contains(flat, "Leave every credential value out of your note"); asks != credential {
				t.Errorf("envelope asks to leave credential values out = %v:\n%s", asks, env.Text)
			}
			// Only a rehome asks for the work to be pushed first: the
			// workspace it was done in stays on the machine left behind.
			if asks := strings.Contains(flat, "commit and push any work you want to keep"); asks != (testCase.reason == store.RotationReasonRehome) {
				t.Errorf("envelope asks for the work to be pushed = %v:\n%s", asks, env.Text)
			}
			// The cause is told once: the fill sentence must not ride along
			// on a rotation the operator asked for.
			if testCase.reason != store.RotationReasonFill && strings.Contains(env.Text, "filling up") {
				t.Errorf("a %s rotation still blames the context window:\n%s", testCase.reason, env.Text)
			}
		})
	}
}

// TestRotationPreamble pins what a fresh session starts from after a
// deliberate rotation: the restated mission, the handoff note (capped), and
// the recent replies.
func TestRotationPreamble(t *testing.T) {
	loopRecord := &store.Loop{Name: "r", Mission: "keep the tests green"}
	preamble := RotationPreamble(loopRecord, store.RotationReasonFill, "resume reviewing PR 7", []string{"looked at PR 7"})
	for _, want := range []string{
		"your context was rotated",
		"keep the tests green",
		"Handoff note from your previous session:\nresume reviewing PR 7",
		"- looked at PR 7",
	} {
		if !strings.Contains(preamble, want) {
			t.Errorf("preamble missing %q:\n%s", want, preamble)
		}
	}

	huge := strings.Repeat("x", maxHandoffNote+1000)
	capped := RotationPreamble(loopRecord, store.RotationReasonFill, huge, nil)
	if strings.Contains(capped, huge) {
		t.Error("oversized handoff note was carried uncapped")
	}
	if !strings.Contains(capped, strings.Repeat("x", maxHandoffNote)+"…") {
		t.Error("capped handoff note missing its truncation marker")
	}

	// After a mission change the successor is told its mission is new and
	// the note predates it; after any other rotation, neither.
	changed := RotationPreamble(loopRecord, store.RotationReasonMission, "resume reviewing PR 7", nil)
	for _, want := range []string{
		"your mission was changed and your context rotated",
		"keep the tests green",
		"written under your previous mission:\nresume reviewing PR 7",
	} {
		if !strings.Contains(changed, want) {
			t.Errorf("mission-change preamble missing %q:\n%s", want, changed)
		}
	}
	if strings.Contains(preamble, "mission was changed") || strings.Contains(preamble, "previous mission") {
		t.Errorf("a fill rotation's preamble speaks of a mission change:\n%s", preamble)
	}

	// After a rehome the successor is told it moved, and that the note
	// names the machine it left.
	moved := RotationPreamble(loopRecord, store.RotationReasonRehome, "PR 7 is pushed", nil)
	for _, want := range []string{
		"you were moved into your own docker workstation",
		"keep the tests green",
		"written on that machine:\nPR 7 is pushed",
	} {
		if !strings.Contains(moved, want) {
			t.Errorf("rehome preamble missing %q:\n%s", want, moved)
		}
	}
	if strings.Contains(preamble, "workstation") {
		t.Errorf("a fill rotation's preamble speaks of a move:\n%s", preamble)
	}
}

// TestTruncateRespectsRuneBoundaries pins that prompt truncation never
// splits a multi-byte rune: model-authored text is freely non-ASCII, and a
// byte slice through a rune would feed the session invalid UTF-8.
func TestTruncateRespectsRuneBoundaries(t *testing.T) {
	twoByte := strings.Repeat("é", 300)
	got := truncate(twoByte, 5) // byte 5 falls inside the third é
	if !utf8.ValidString(got) {
		t.Fatalf("truncate produced invalid UTF-8: %q", got)
	}
	if got != "éé…" {
		t.Fatalf("truncate(é×300, 5) = %q, want %q", got, "éé…")
	}
	if truncate("short", 10) != "short" {
		t.Fatal("text under the cap must pass through untouched")
	}
}

// TestCatalogSection: what a loop is told about who it can reach, and — the
// part it cannot work out for itself — what is missing when it cannot reach
// someone (#45).
func TestCatalogSection(t *testing.T) {
	telegramInFleet := Conversations{Surface: "Telegram", Channels: []Channel{fleetChannel}}
	loopRecord := &store.Loop{Name: "terra", Mission: "m"}
	enes := Person{Username: "enesalatas", Display: "Enes"}
	cases := []struct {
		name          string
		cat           Catalog
		want, notWant []string
	}{
		{
			name: "a fleet with peers, people and a reachable owner",
			cat: Catalog{
				BotUsername: "terra_spool_bot",
				Peers: []Peer{{Name: "milo", Mission: "Product Owner", BotUsername: "milo_spool_bot", Surface: "telegram"},
					{Name: "quinn", Mission: "Quality Reviewer"}},
				People: []Person{enes}, Owner: &enes, OwnerDMReady: true,
				Conversations: telegramInFleet,
			},
			want: []string{
				"You are @terra, posting in telegram as @terra_spool_bot",
				"Your owner is @enesalatas (Enes); owner_dm reaches them privately",
				"@milo — Product Owner",
				"(posts as @milo_spool_bot in telegram)",
				"@quinn — Quality Reviewer",
				"@mentioning a person in a channel is public",
			},
		},
		{
			name: "a loop on Slack",
			cat: Catalog{
				BotUsername: "terra",
				Peers:       []Peer{{Name: "milo", Mission: "Product Owner", BotUsername: "milo", Surface: "slack"}},
				People:      []Person{enes}, Owner: &enes, OwnerDMReady: true,
				Conversations: Conversations{Surface: "Slack", Channels: []Channel{fleetChannel}},
			},
			want: []string{
				"You are @terra, posting in slack as @terra",
				"(posts as @milo in slack)",
				"Your owner is @enesalatas (Enes); owner_dm reaches them privately",
				"owner_dm      your owner's private Slack chat",
				`"[message from enes via web · channel:fleet · ref:42 · ...]"`,
			},
			notWant: []string{"telegram"},
		},
		{
			name: "people who have messaged the loop privately",
			cat: Catalog{
				People: []Person{enes, {Username: "Alice", TGUserID: 2}, {Display: "Bob", TGUserID: 3}}, Owner: &enes, OwnerDMReady: true,
				Private:       []Person{{Username: "Alice", TGUserID: 2}, {Display: "Bob", TGUserID: 3}},
				Conversations: telegramInFleet,
			},
			want: []string{
				"Each person is a\n  conversation of their own, dm:<name> as its header names it",
				"messaged you\n  privately: dm:alice, dm:3 (Bob).",
				"dm:<name>     a private Telegram chat with anyone else allowed",
				"Only owner_dm and dm:<name> are kept from the hub's members",
			},
		},
		{
			name:    "nobody has messaged the loop privately",
			cat:     Catalog{People: []Person{enes}, Owner: &enes, OwnerDMReady: true, Conversations: telegramInFleet},
			want:    []string{"messaged you\n  privately: nobody yet."},
			notWant: []string{"dm:enesalatas"},
		},
		{
			name: "an owner who has never written",
			cat:  Catalog{People: []Person{enes}, Owner: &enes, Conversations: telegramInFleet},
			want: []string{
				"there is no private chat with",
				"until they\n  message your bot once. Ask in control_room rather than retrying",
			},
			notWant: []string{"owner_dm reaches them privately"},
		},
		{
			name: "an owner user with no link on the surface",
			cat: Catalog{OwnerUser: "noa", Conversations: telegramInFleet,
				OwnerUnreachable: OwnerUnreachable(&store.Loop{TGBotToken: "synthetic", OwnerReach: store.OwnerNoLink})},
			want: []string{
				"Your owner is noa, a user of this hub, but owner_dm can't reach them:\n" +
					"  your owner has no Telegram account linked, so nothing reaches them here; they link one in the control room, Settings → Account.\n  Until it can, ask in control_room.\n",
			},
			notWant: []string{"no owner configured", "message your bot once"},
		},
		{
			name: "an owner user whose sender is blocked",
			cat: Catalog{OwnerUser: "noa", Conversations: telegramInFleet,
				OwnerUnreachable: OwnerUnreachable(&store.Loop{TGBotToken: "synthetic", OwnerReach: store.OwnerBlocked})},
			want:    []string{"your owner's Telegram account is blocked on this hub"},
			notWant: []string{"no owner configured"},
		},
		{
			name: "an owner user linked in another Slack workspace",
			cat: Catalog{OwnerUser: "noa", Conversations: telegramInFleet,
				OwnerUnreachable: OwnerUnreachable(&store.Loop{SlackBotToken: "synthetic", OwnerReach: store.OwnerOtherWorkspace})},
			want:    []string{"your owner's Slack account is in another workspace than this loop's app"},
			notWant: []string{"no owner configured"},
		},
		{
			name: "no surface, an owner user it can't reach",
			cat: Catalog{OwnerUser: "noa", Conversations: Conversations{Channels: []Channel{fleetChannel}},
				OwnerUnreachable: "unused"},
			want:    []string{"Your owner is noa, a user of this hub.\n", "You have no surface attached"},
			notWant: []string{"unused", "no owner configured"},
		},
		{
			name:    "no owner at all",
			cat:     Catalog{Conversations: telegramInFleet},
			want:    []string{"no owner configured, so owner_dm has nobody to reach.\n  Ask in control_room"},
			notWant: []string{"Your owner is"},
		},
		{
			name: "a paused peer is listed and marked, never as reaching nobody",
			cat: Catalog{
				Peers: []Peer{{Name: "milo", Mission: "PO"}, {Name: "quinn", Mission: "QA", Paused: true}},
				Conversations: Conversations{Surface: "Telegram", Channels: []Channel{
					{Name: "fleet", Loops: []string{"milo", "quinn"}, Paused: []string{"quinn"}},
				}},
			},
			want: []string{
				"nobody. One marked (paused) is still in its channels, held back by\n" +
					"  the operator: a mention reaches it when it is resumed, and @all\n  leaves it out:\n",
				"    @milo — PO\n",
				"    @quinn (paused) — QA\n",
				"      loops: @milo, @quinn (paused)\n",
			},
		},
		{
			name:    "no paused peer, no word of pausing",
			cat:     Catalog{Peers: []Peer{{Name: "milo", Mission: "PO"}}, Conversations: telegramInFleet},
			want:    []string{"a name not on this list reaches\n  nobody:\n"},
			notWant: []string{"paused"},
		},
		{
			name:    "a lone loop",
			cat:     Catalog{Owner: &enes, OwnerDMReady: true, Conversations: telegramInFleet},
			want:    []string{"No other loop is in your channels right now"},
			notWant: []string{"The people who can talk to this fleet"},
		},
		{
			name: "no surface: no owner_dm, and control_room is every user's line",
			cat: Catalog{People: []Person{enes}, Owner: &enes, Peers: []Peer{{Name: "milo", Mission: "PO"}},
				Conversations: Conversations{Channels: []Channel{fleetChannel}}},
			want: []string{
				"Your owner is @enesalatas (Enes).\n",
				"You have no surface attached, so there is no owner_dm",
				"@milo — PO",
				"Nothing is private to one person: every user of this hub reads\n  control_room.",
			},
			notWant: []string{"owner_dm reaches them", "Only owner_dm is private", "posting in telegram", "control_room is private",
				"owner_dm is private to your owner", "dm:<name>"},
		},
		{
			name: "in no channel: no peers, no people, ask in control_room",
			cat: Catalog{BotUsername: "terra_spool_bot", People: []Person{enes}, Owner: &enes,
				Peers: []Peer{{Name: "milo", Mission: "PO"}}, Conversations: Conversations{Surface: "Telegram"}},
			want: []string{
				"You are in no channel: no other loop can reach you",
				"Ask in control_room rather than retrying",
			},
			notWant: []string{"@milo", "The people who can talk to this fleet", "Ask in the group"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			prompt := SystemPrompt(loopRecord, testCase.cat, nil, testVersion)
			for _, want := range testCase.want {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt missing %q:\n%s", want, prompt)
				}
			}
			for _, notWant := range testCase.notWant {
				if strings.Contains(prompt, notWant) {
					t.Errorf("prompt should not contain %q:\n%s", notWant, prompt)
				}
			}
		})
	}
}

// TestPersonLabel: a person is named the way a loop must address them, with
// the display name only when it adds something.
func TestPersonLabel(t *testing.T) {
	cases := []struct {
		person Person
		want   string
	}{
		{Person{Username: "enesalatas", Display: "Enes"}, "@enesalatas (Enes)"},
		{Person{Username: "enes", Display: "enes"}, "@enes"},
		{Person{Username: "enes"}, "@enes"},
		{Person{Display: "Enes"}, "Enes"},
		{Person{TGUserID: 4242}, "telegram user 4242 (no handle — you cannot mention them)"},
		{Person{SlackUserID: "U0ENES"}, "slack user U0ENES (no handle — you cannot mention them)"},
	}
	for _, testCase := range cases {
		if got := testCase.person.Label(); got != testCase.want {
			t.Errorf("Label(%+v) = %q, want %q", testCase.person, got, testCase.want)
		}
	}
}

// TestDecidePrompt pins the three cases a wake distinguishes (#162), the
// third of which is the one that is easy to get wrong: a session with no
// recorded hash — every loop in a running fleet the day the column ships —
// must adopt this wake's prompt rather than be left untracked, or the first
// rule saved after the migration goes unannounced.
func TestDecidePrompt(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		fresh    bool
		known    string
		rendered string
		want     promptOutcome
	}{
		{"a fresh session runs what it was spawned with", true, "", "abc", promptAdopt},
		{"a fresh session ignores whatever the old one ran", true, "old", "abc", promptAdopt},
		{"a session from before the column is adopted, not announced", false, "", "abc", promptAdopt},
		{"an unchanged prompt says nothing", false, "abc", "abc", promptUnchanged},
		{"a changed prompt is announced", false, "old", "abc", promptChanged},
	} {
		if got := decidePrompt(testCase.fresh, testCase.known, testCase.rendered); got != testCase.want {
			t.Errorf("%s: decidePrompt(%v, %q, %q) = %v, want %v",
				testCase.name, testCase.fresh, testCase.known, testCase.rendered, got, testCase.want)
		}
	}
}

// TestStandingInstructionsPreambleCarriesEverythingThatChanges: the note is
// what binds a loop until its prompt is replaced, so it has to carry the
// loop's own mission as well as the fleet's rules and catalog — a note that
// named only the fleet's sections would announce a change and then show a
// loop its unchanged rules while an edited mission went undelivered.
//
// And it must not replay the prompt's worked examples. The prompt teaches
// envelope headers by showing one, so a verbatim copy puts a plausible
// "ref:42" into the transcript in a position that reads like an arriving
// message — the invented reference ADR-0025 exists to prevent.
func TestStandingInstructionsPreambleCarriesEverythingThatChanges(t *testing.T) {
	loopRecord := &store.Loop{Name: "aster", Mission: "keep the tests green", Pacing: store.PacingFixed}
	rules := []*store.FleetRule{{Title: "sign your work", Body: "End every artifact with your name.", Enabled: true}}
	note := StandingInstructionsPreamble(loopRecord, Catalog{}, rules, testVersion)

	if !strings.HasPrefix(note, "[system note · your standing instructions changed]") {
		t.Fatalf("the note must open with its header:\n%s", note)
	}
	for _, want := range []string{
		"MISSION\nkeep the tests green",
		"FLEET RULES\n1. sign your work",
		"WHO YOU CAN ADDRESS",
		"Other\nparts of the prompt may have changed too",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note lacks %q:\n%s", want, note)
		}
	}
	if strings.Contains(note, "ref:") {
		t.Fatalf("the note replays an example reference into the transcript:\n%s", note)
	}
}

// TestStandingInstructionsPreambleWithoutRules says so rather than omitting
// the section: a loop that just had its last rule disabled must be able to
// tell "no rules" from "rules not mentioned".
func TestStandingInstructionsPreambleWithoutRules(t *testing.T) {
	loopRecord := &store.Loop{Name: "aster", Mission: "m", Pacing: store.PacingFixed}
	if note := StandingInstructionsPreamble(loopRecord, Catalog{}, nil, testVersion); !strings.Contains(note, "FLEET RULES\nThere are no fleet rules in force.") {
		t.Fatalf("a ruleless note does not say so:\n%s", note)
	}
}

// TestSendFailureEnvelope pins what a loop is told about its own lost
// messages: which message, where it was going, and why it never got there —
// enough to decide whether to say it again (#154).
func TestSendFailureEnvelope(t *testing.T) {
	now := time.Date(2026, 9, 18, 20, 0, 0, 0, time.UTC)
	env := SendFailureEnvelope(now, []*store.Message{{
		ID:           7,
		Conversation: store.ConversationOwnerDM,
		Text:         "the deploy is wedged, can you look",
		SendFailedAt: now.Add(-12 * time.Minute).UnixMilli(),
		SendError:    "telegram: bot was blocked by the user",
	}})
	for _, want := range []string{
		"1 of your messages never arrived",
		"2026-09-18 20:00 UTC",
		"ref:7",
		"owner_dm",
		"telegram: bot was blocked by the user",
		"the deploy is wedged, can you look",
		"not sent again unless you send them again",
		// The loop is told how to close the failure it is about to
		// resend, or the operator clears by hand a thing that was dealt
		// with (#270), and how to close one it will not say again (#561).
		`send_message's "resends"`,
		`send_message with "dismiss"`,
		"leave it for the\noperator",
		"next two\nturns, marked as a reminder",
		// how stale the words are, which bears on whether to say them
		"ref:7 to owner_dm, 12m ago:",
	} {
		if !strings.Contains(env.Text, want) {
			t.Errorf("envelope missing %q:\n%s", want, env.Text)
		}
	}
}

// TestSendFailureEnvelopeDestinations pins that the note names the
// destination in the words send_message takes, so the loop can act on it
// without translating a chat id.
func TestSendFailureEnvelopeDestinations(t *testing.T) {
	cases := map[string]string{
		store.ConversationOwnerDM:     "owner_dm",
		store.ConversationGroup:       "group",
		store.ConversationControlRoom: "control_room",
		"":                            "an unknown destination",
	}
	for conversation, want := range cases {
		got := destinationOf(&store.Message{Conversation: conversation})
		if got != want {
			t.Errorf("destinationOf(%q) = %q, want %q", conversation, got, want)
		}
	}
}

// TestSendFailureEnvelopeCapsTheList pins that an outage's worth of lost
// sends does not bury the wake's own work: the first few are named and the
// rest are counted.
func TestSendFailureEnvelopeCapsTheList(t *testing.T) {
	var lost []*store.Message
	for i := 1; i <= maxSendFailuresTold+3; i++ {
		lost = append(lost, &store.Message{
			ID: int64(i), Conversation: store.ConversationGroup, Channel: "fleet",
			Text: "x", SendFailedAt: 1, SendError: "timeout",
		})
	}
	text := SendFailureEnvelope(time.Now(), lost).Text
	if !strings.Contains(text, "8 of your messages never arrived") {
		t.Errorf("envelope does not count all of them:\n%s", text)
	}
	if !strings.Contains(text, "and 3 more") {
		t.Errorf("envelope does not count the remainder:\n%s", text)
	}
	if strings.Contains(text, MessageRef(int64(maxSendFailuresTold+1))) {
		t.Errorf("envelope lists past the cap:\n%s", text)
	}
}

// TestSendFailureEnvelopeWithoutAReason pins that a failure the surface did
// not explain still reaches the loop.
func TestSendFailureEnvelopeWithoutAReason(t *testing.T) {
	text := SendFailureEnvelope(time.Now(), []*store.Message{
		{ID: 3, Conversation: store.ConversationGroup, Channel: "fleet", Text: "x", SendFailedAt: 1},
	}).Text
	if !strings.Contains(text, "no reason recorded") {
		t.Errorf("envelope missing the unexplained-failure wording:\n%s", text)
	}
}

// TestPromptSaysWhichRuloWokeTheLoop: a loop can name its own build, in both
// renderings. The preamble matters as much as the system prompt — a hub
// restarted onto a new build resumes its loops' sessions, so the preamble is
// the only place a running loop can learn its version changed (#225).
func TestPromptSaysWhichRuloWokeTheLoop(t *testing.T) {
	loopRecord := &store.Loop{Name: "terra", Mission: "m"}
	want := "You run on Rulo " + testVersion + "."

	prompt := SystemPrompt(loopRecord, Catalog{}, nil, testVersion)
	if !strings.Contains(prompt, want) {
		t.Errorf("the system prompt does not say which Spool woke the loop:\n%s", prompt)
	}
	note := StandingInstructionsPreamble(loopRecord, Catalog{}, nil, testVersion)
	if !strings.Contains(note, want) {
		t.Errorf("the standing-instructions note does not carry the version:\n%s", note)
	}

	// Shape, not just presence: the line is a bullet in both renderings, and
	// neither caller leaves a gap around it. A prompt is read, so a stray
	// blank line or an unbulleted paragraph mid-list is a defect in it.
	for name, got := range map[string]string{"system prompt": prompt, "standing note": note} {
		if !strings.Contains(got, "\n- "+want) {
			t.Errorf("%s does not render the version as a bullet:\n%s", name, got)
		}
		if strings.Contains(got, "\n\n\n") {
			t.Errorf("%s has a double blank line in it:\n%q", name, got)
		}
	}

	// In the system prompt it sits inside HOW THIS WORKS, among the bullets
	// rather than wedged between them and the pacing trailer.
	how := prompt[strings.Index(prompt, "HOW THIS WORKS"):]
	if trailer := strings.Index(how, "[next-wake:"); trailer < strings.Index(how, want) {
		t.Error("the version line falls after the pacing trailer, which ends the section")
	}
}

// TestUnknownVersionSaysNothing: a build that cannot name itself must not
// tell a loop it runs on the empty string.
func TestUnknownVersionSaysNothing(t *testing.T) {
	loopRecord := &store.Loop{Name: "terra", Mission: "m"}
	for name, got := range map[string]string{
		"system prompt": SystemPrompt(loopRecord, Catalog{}, nil, ""),
		"standing note": StandingInstructionsPreamble(loopRecord, Catalog{}, nil, ""),
	} {
		if strings.Contains(got, "You run on Rulo") {
			t.Errorf("%s names a version it does not have:\n%s", name, got)
		}
	}
}

// TestPromptTeachesOnlyTheLoopsConversations: the addressing half of the
// prompt is rendered from the conversations the loop has (#288), so a loop
// is never taught a destination the hub would refuse it.
func TestPromptTeachesOnlyTheLoopsConversations(t *testing.T) {
	loopRecord := &store.Loop{Name: "terra", Mission: "m"}
	cases := []struct {
		name          string
		conv          Conversations
		want, notWant []string
	}{
		{
			name: "no surface, in no channel",
			conv: Conversations{},
			want: []string{
				"e.g.\n  \"[message from enes via web · control_room · ref:43 · ...]\". Answer",
				"    control_room  your thread in the Rulo web UI, which every user of",
				"You are in no channel, so nothing you send fans out",
				"You are in no channel: no other loop can reach you",
				"you need: in control_room.",
			},
			notWant: []string{"owner_dm ", "    group ", "Telegram", "telegram", "channel:<name>", "fleet channel",
				"never quote or relay it there"},
		},
		{
			name: "no surface, in a channel",
			conv: Conversations{Channels: []Channel{fleetChannel}},
			want: []string{
				"\"[message from enes via web · channel:fleet · ref:42 · ...]\" or",
				"    channel:<name>\n                  one of your channels",
				"only the loops and people you @mention in it receive it",
				"@all in a channel reaches every other loop in that channel",
				"direct conversation (control_room) stays out\n  of your channels",
				"you need: in control_room, or @mention them in\n  a channel when others should see it.",
			},
			notWant: []string{"    owner_dm ", "Telegram", "telegram", "    group ", "fleet channel", "the group"},
		},
		{
			name: "Telegram, in no channel",
			conv: Conversations{Surface: "Telegram"},
			want: []string{
				"\"[message from @enes via telegram dm · owner_dm · ref:42 · ...]\" or",
				"    owner_dm      your owner's private Telegram chat",
				"you need: privately via owner_dm, or in control_room.",
			},
			notWant: []string{"    group ", "channel:<name>", "@all in a channel"},
		},
		{
			name: "in two channels",
			conv: Conversations{Channels: []Channel{fleetChannel, {Name: "backend", Description: "Go core", Loops: []string{"milo", "quinn"}}}},
			want: []string{
				"    channel:<name>\n                  one of your channels",
				"- A new message in a channel must @mention at least one loop or person in\n  it.",
				"in a channel it reaches the\n  author",
				"    channel:backend — Go core\n      loops: @milo, @quinn\n",
				"    channel:fleet\n      no other loop is in it yet, so nothing said there reaches anyone\n",
				"stays out\n  of your channels",
			},
			notWant: []string{"    group ", "You are in no channel", "fleet channel", "the group"},
		},
		{
			name: "Telegram, in a channel",
			conv: Conversations{Surface: "Telegram", Channels: []Channel{fleetChannel}},
			want: []string{
				"\"[message from enes via web · channel:fleet · ref:42 · ...]\" or",
				"    owner_dm      your owner's private Telegram chat",
				"direct conversation (owner_dm, dm:<name>, control_room)",
				"- Keep what your owner tells you in owner_dm, and what anyone tells you in",
			},
			notWant: []string{"    group ", "fleet channel"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			prompt := SystemPrompt(loopRecord, Catalog{Conversations: testCase.conv}, nil, testVersion)
			for _, want := range testCase.want {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt missing %q:\n%s", want, prompt)
				}
			}
			for _, notWant := range testCase.notWant {
				if strings.Contains(prompt, notWant) {
					t.Errorf("prompt should not contain %q:\n%s", notWant, prompt)
				}
			}
		})
	}
}

// A person is in every channel the loop is in, room or not, and the prompt
// lists the people once; a room is named where it carries a channel
// (ADR-0068).
func TestPromptTeachesPeopleInEveryChannel(t *testing.T) {
	loopRecord := &store.Loop{Name: "terra", Mission: "m"}
	people := []Person{{Username: "enesalatas"}}
	backend := Channel{Name: "backend", Loops: []string{"milo"}, Room: true}
	release := Channel{Name: "release", Loops: []string{"quinn"}}
	cases := []struct {
		name          string
		conv          Conversations
		want, notWant []string
	}{
		{
			name: "one channel with a room and one without",
			conv: Conversations{Surface: "Telegram", Channels: []Channel{backend, release}},
			want: []string{
				"    channel:backend\n      loops: @milo\n      its Telegram room carries it, so the people there read it\n",
				"    channel:release\n      loops: @quinn\n- The people",
				"- The people who can talk to this fleet:\n    @enesalatas\n",
				"@mentioning a person in a channel is public: everyone who reads the\n  channel sees it, and it never reaches them privately.",
				"only the loops and people you @mention in it receive it",
				"@mention them in\n  a channel when others should see it.",
			},
			notWant: []string{"No person is in", "where its room is listed", "no person\n                  is in a channel yet"},
		},
		{
			name: "a channel with no room and no other loop",
			conv: Conversations{Channels: []Channel{{Name: "backend"}}},
			want: []string{
				"    channel:backend\n      no other loop is in it yet\n- The people",
				"- The people who can talk to this fleet:\n    @enesalatas\n",
			},
			notWant: []string{"nothing said there reaches anyone", "No person is in"},
		},
		{
			name:    "in no channel",
			conv:    Conversations{Surface: "Telegram"},
			notWant: []string{"The people who can talk to this fleet", "@mentioning a person"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			prompt := SystemPrompt(loopRecord, Catalog{Conversations: testCase.conv, People: people}, nil, testVersion)
			for _, want := range testCase.want {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt missing %q:\n%s", want, prompt)
				}
			}
			for _, notWant := range testCase.notWant {
				if strings.Contains(prompt, notWant) {
					t.Errorf("prompt should not contain %q:\n%s", notWant, prompt)
				}
			}
		})
	}
}

// A loop's channel is carried by a room only when the loop's own surface
// has bound one to it: an unbound room, or a room on another surface,
// carries nothing.
func TestConversationsOfReadsRooms(t *testing.T) {
	self := &store.Loop{ID: "l1", Name: "terra", TGBotToken: "t", Status: store.StatusActive}
	channels := []*store.Channel{
		{Name: "backend", LoopIDs: []string{"l1"}},
		{Name: "release", LoopIDs: []string{"l1"}, Team: "red"},
		{Name: "design", LoopIDs: []string{"l1"}},
	}
	rooms := []*store.Room{
		{LoopID: "l1", Surface: store.SurfaceTelegram, RoomID: "-1", Channel: "backend"},
		{LoopID: "l1", Surface: store.SurfaceSlack, RoomID: "C1", Channel: "release"},
		{LoopID: "l1", Surface: store.SurfaceTelegram, RoomID: "-2"},
	}
	conv := ConversationsOf(self, channels, []*store.Loop{self}, rooms)
	for name, want := range map[string]bool{"backend": true, "release": false, "design": false} {
		if channel, _ := conv.Channel(name); channel.Room != want {
			t.Errorf("%s carried by a room = %v, want %v", name, channel.Room, want)
		}
	}
}

func TestConversationsOf(t *testing.T) {
	cases := []struct {
		loop store.Loop
		want string
	}{
		{store.Loop{}, "control_room"},
		{store.Loop{TGBotToken: "synthetic"}, "owner_dm dm:<name> control_room"},
	}
	for _, testCase := range cases {
		if got := strings.Join(ConversationsOf(&testCase.loop, nil, nil, nil).Destinations(), " "); got != testCase.want {
			t.Errorf("ConversationsOf(%+v) = %q, want %q", testCase.loop, got, testCase.want)
		}
	}
}

// A loop's channels are the ones it is a member of, and each lists the
// other loops in it that aren't archived, a paused one marked (#1648).
func TestConversationsOfChannels(t *testing.T) {
	self := &store.Loop{ID: "l1", Name: "terra", Status: store.StatusActive}
	loops := []*store.Loop{
		self,
		{ID: "l2", Name: "quinn", Status: store.StatusActive},
		{ID: "l3", Name: "milo", Status: store.StatusActive},
		{ID: "l4", Name: "iris", Status: store.StatusPaused},
	}
	channels := []*store.Channel{
		{Name: "backend", Description: "Go core", LoopIDs: []string{"l2", "l1", "l3", "l4"}},
		{Name: "design", LoopIDs: []string{"l4"}},
		{Name: "release", LoopIDs: []string{"l1"}, Team: "red"},
	}
	conv := ConversationsOf(self, channels, loops, nil)
	if got := strings.Join(conv.Destinations(), " "); got != "channel:backend channel:release control_room" {
		t.Errorf("destinations = %q", got)
	}
	backend, ok := conv.Channel("backend")
	if !ok || backend.Description != "Go core" || strings.Join(backend.Loops, " ") != "iris milo quinn" ||
		strings.Join(backend.Paused, " ") != "iris" {
		t.Errorf("backend = %+v, %v; want its description and the other loops by name, paused iris marked", backend, ok)
	}
	if release, _ := conv.Channel("release"); release.Team != "red" {
		t.Errorf("release = %+v, want red's", release)
	}
	if _, ok := conv.Channel("design"); ok {
		t.Error("a channel the loop is not in is one of its conversations")
	}
}

// A loop is told each voter's choice by option number and text, a vote
// taken back as such, at most maxVotesTold of them with the rest counted,
// and a closed poll's whole tally.
func TestPollsEnvelope(t *testing.T) {
	poll := &store.Poll{MessageID: 42, Options: []string{"yes", "no", "later"}, Multiple: true}
	message := &store.Message{ID: 42, Conversation: store.ConversationGroup, Channel: "fleet", Text: "ship friday?"}
	votes := []ToldVote{
		{Voter: "milo", Choice: []int{0, 2}, Poll: poll, Message: message},
		{Voter: "quinn", Choice: []int{}, Poll: poll, Message: message},
	}
	for i := range maxVotesTold {
		votes = append(votes, ToldVote{Voter: fmt.Sprintf("v%d", i), Choice: []int{1}, Poll: poll, Message: message})
	}
	closes := []ToldClose{{Poll: poll, Message: message, Votes: []*store.Vote{
		{Voter: "milo", Choice: []int{0, 2}}, {Voter: "iris", Choice: []int{0}},
	}}}
	text := PollsEnvelope(time.Now(), votes, closes).Text
	for _, want := range []string{
		`- milo chose 1. yes, 3. later in your poll ref:42 in channel:fleet, "ship friday?"`,
		`- quinn took back their vote in your poll ref:42`,
		"- and 2 more",
		`- your poll ref:42 in channel:fleet, "ship friday?" has closed. The result:` +
			"\n  1. yes: 2 (milo, iris)\n  2. no: 0\n  3. later: 1 (milo)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the note lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "v8 chose") {
		t.Errorf("the note lists more than %d votes:\n%s", maxVotesTold, text)
	}
}

// A poll delivered to a loop shows its ballot under the question, the
// options numbered as a vote names them.
func TestAPollIsShownNumbered(t *testing.T) {
	closes := time.Date(2026, 10, 3, 14, 0, 0, 0, time.UTC)
	env := MessageEnvelope(time.Now(), Inbound{Author: "alpha", FromLoop: true, Text: "ship friday?", Ref: "ref:42",
		Poll: &store.Poll{Options: []string{"yes", "no"}, Multiple: true, ClosesAt: closes.UnixMilli()}})
	if want := "ship friday?\n\n[poll · pick any · closes 2026-10-03 14:00 UTC]\n1. yes\n2. no"; !strings.HasSuffix(env.Text, want) {
		t.Errorf("the envelope ends %q, want %q", env.Text, want)
	}
}

// TestSendFailureEnvelopeMarksReminders pins that a failure the loop has
// been told of before reads as a reminder, and that the last one says so:
// it is the loop's last turn to act before the failure is the operator's
// (#561). A first telling carries no mark.
func TestSendFailureEnvelopeMarksReminders(t *testing.T) {
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	failed := now.Add(-3 * time.Hour).UnixMilli()
	text := SendFailureEnvelope(now, []*store.Message{
		{ID: 1, Conversation: store.ConversationGroup, Channel: "fleet", Text: "new", SendFailedAt: failed, SendError: "timeout"},
		{ID: 2, Conversation: store.ConversationGroup, Channel: "fleet", Text: "once", SendFailedAt: failed, SendError: "timeout",
			SendFailureTellings: 1},
		{ID: 3, Conversation: store.ConversationGroup, Channel: "fleet", Text: "twice", SendFailedAt: failed, SendError: "timeout",
			SendFailureTellings: 2},
	}).Text
	for _, want := range []string{
		"- ref:1 to channel:fleet, 3h ago: timeout",
		"- ref:2 to channel:fleet, 3h ago, reminder 1 of 2: timeout",
		"- ref:3 to channel:fleet, 3h ago, last reminder: timeout",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("envelope missing %q:\n%s", want, text)
		}
	}
}

// TestFailedAgo pins the grain of a lost send's age.
func TestFailedAgo(t *testing.T) {
	now := time.Date(2026, 10, 3, 18, 0, 0, 0, time.UTC)
	for age, want := range map[time.Duration]string{
		10 * time.Second: "just now",
		59 * time.Minute: "59m ago",
		47 * time.Hour:   "47h ago",
		72 * time.Hour:   "3d ago",
	} {
		if got := failedAgo(now, now.Add(-age).UnixMilli()); got != want {
			t.Errorf("failedAgo(%v) = %q, want %q", age, got, want)
		}
	}
}

// TestSendFailureEnvelopeQuotesShort pins the excerpt's length: the note
// repeats while a failure is unresolved, so it quotes enough to recognise
// the message and no more (#561).
func TestSendFailureEnvelopeQuotesShort(t *testing.T) {
	long := strings.Repeat("a", 59) + "bcdef"
	text := SendFailureEnvelope(time.Now(), []*store.Message{
		{ID: 1, Conversation: store.ConversationGroup, Channel: "fleet", Text: long, SendFailedAt: 1},
	}).Text
	if !strings.Contains(text, strings.Repeat("a", 59)) || strings.Contains(text, "bcdef") {
		t.Errorf("the excerpt is not the first %d characters:\n%s", maxLostExcerpt, text)
	}
}

// The system prompt says what a correction's header means, whatever
// conversations the loop has (ADR-0055).
func TestTheSystemPromptExplainsACorrection(t *testing.T) {
	for _, conversations := range []Conversations{{Channels: []Channel{fleetChannel}}, {}} {
		prompt := SystemPrompt(&store.Loop{Name: "terra", Mission: "m"}, Catalog{Conversations: conversations}, nil, testVersion)
		if !strings.Contains(prompt, `carries their new words for ref:N`) || !strings.Contains(prompt, `"deleted ref:N" means they took ref:N back`) {
			t.Errorf("in %d channels: the prompt does not explain a correction", len(conversations.Channels))
		}
	}
}

// A loop in a team is told its team's name and description, its first line
// with no doubled full stop, above the team's channels, which are listed
// before its hub channels; a team the loop holds no channel of is one line
// (ADR-0066).
func TestTheCatalogNamesTheLoopsTeam(t *testing.T) {
	loopRecord := &store.Loop{Name: "terra"}
	conv := Conversations{Channels: []Channel{
		{Name: "ops", Loops: []string{"milo"}},
		{Name: "red", Team: "red", Loops: []string{"quinn"}},
	}}
	inRed := Catalog{Conversations: conv, Team: &Team{Name: "red", Description: "Builds the hub.\nSecond line."}}
	got := inRed.section(loopRecord)
	want := "- You are in the team red — Builds the hub.\n" +
		"  Its channels come first below, and only its loops can be in them.\n" +
		"- Your channels, each its own conversation:"
	if !strings.Contains(got, want) {
		t.Errorf("the section lacks %q:\n%s", want, got)
	}
	if red, ops := strings.Index(got, "channel:red"), strings.Index(got, "channel:ops"); red < 0 || ops < red {
		t.Errorf("red's channel is not listed before the hub channel:\n%s", got)
	}
	if strings.Contains(got, "Second line") {
		t.Errorf("the team's description shows more than its first line:\n%s", got)
	}

	hubOnly := Catalog{Conversations: Conversations{Channels: conv.Channels[:1]}, Team: &Team{Name: "default"}}
	got = hubOnly.section(loopRecord)
	if !strings.Contains(got, "- You are in the team default.\n- Your channels") || strings.Contains(got, "Its channels come first") {
		t.Errorf("a team the loop holds no channel of is not one line:\n%s", got)
	}

	inNone := Catalog{Conversations: Conversations{Channels: conv.Channels[:1]}}
	if got := inNone.section(loopRecord); strings.Contains(got, "team") {
		t.Errorf("a loop in no team is told of one:\n%s", got)
	}
}

// fleetChannel is a channel every loop of a test hub is in, as an upgraded
// hub's fleet channel became (ADR-0068).
var fleetChannel = Channel{Name: "fleet"}

// A tick reminds a loop of both its trailers, in either pacing's wording
// (#1514): the next wake, in both its forms (#1897), and the doing line
// beside it.
func TestTickNamesBothTrailers(t *testing.T) {
	now := time.Date(2026, 11, 11, 17, 0, 0, 0, time.UTC)
	for _, pacing := range []string{store.PacingSelf, store.PacingFixed} {
		t.Run(pacing, func(t *testing.T) {
			env := TickEnvelope(now, &store.Loop{Pacing: pacing, MinWakeSec: 300, MaxWakeSec: 14400, TickIntervalSec: 1800})
			if env.Trigger != store.TriggerTick {
				t.Errorf("trigger = %q, want %q", env.Trigger, store.TriggerTick)
			}
			for _, want := range []string{"[tick · 2026-11-11 17:00 UTC", "[next-wake: ", "(allowed range: 5m–4h, or a", "07:00 Europe/Berlin)", "[doing: ...]", "what you are working on"} {
				if !strings.Contains(env.Text, want) {
					t.Errorf("tick lacks %q:\n%s", want, env.Text)
				}
			}
		})
	}
}

// The system prompt tells a loop the clock-time form of its next-wake, in
// either pacing, with the shortest wake that still holds and the hub's own
// zone, which a time with no zone means (#1897).
func TestSystemPromptTellsTheClockTimeForm(t *testing.T) {
	for _, pacing := range []string{store.PacingSelf, store.PacingFixed} {
		t.Run(pacing, func(t *testing.T) {
			prompt := SystemPrompt(&store.Loop{Name: "alpha", Pacing: pacing, MinWakeSec: 300, MaxWakeSec: 14400, TickIntervalSec: 1800},
				Catalog{}, nil, testVersion)
			for _, want := range []string{
				"[next-wake: 07:00 Europe/Berlin] wakes you the next time it is 07:00",
				"up to a day ahead and never sooner than 5m.",
				"[next-wake: 07:00], is in the hub's time zone, " + HubZoneName() + ".",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt lacks %q", want)
				}
			}
			if strings.Contains(prompt, ".\n\n  To wake at") || !strings.Contains(prompt, ".\n  To wake at a time of day") {
				t.Errorf("the clock-time lines do not follow the duration's in the same item")
			}
		})
	}
}

// A clock-time ask the hub did not wake as written is told at the next
// wake: what was asked, what was wrong, and what the hub used (#1897).
func TestWakeProblemEnvelope(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 3, 27, 21, 10, 0, 0, time.UTC)
	cases := []struct {
		problem WakeProblem
		wants   []string
	}{
		{WakeProblem{Asked: "07:00 Mars/Olympus", Reason: WakeUnknownZone, Zone: "Mars/Olympus", Interval: 30 * time.Minute},
			[]string{"[next-wake: 07:00 Mars/Olympus]", `no time zone called "Mars/Olympus"`, "your default interval, 30m after that turn", "such as Europe/Berlin"}},
		{WakeProblem{Asked: "25:00", Reason: WakeNoSuchTime, Interval: 30 * time.Minute},
			[]string{"[next-wake: 25:00]", "no time of day", "your default interval, 30m after that turn", "00:00 to 23:59"}},
		{WakeProblem{Asked: "02:30 Europe/Berlin", Reason: WakeSkippedTime, Zone: "Europe/Berlin",
			Used: time.Date(2027, 3, 28, 3, 30, 0, 0, berlin)},
			[]string{"the clocks in Europe/Berlin skip that", "2027-03-28 03:30 Europe/Berlin (01:30 UTC)"}},
		{WakeProblem{Asked: "21:12", Reason: WakeTooSoon, Shortest: 5 * time.Minute,
			Used: time.Date(2027, 3, 27, 21, 15, 0, 0, time.UTC)},
			[]string{"[next-wake: 21:12]", "shortest wake, 5m", "2027-03-27 21:15 " + HubZoneName() + " (21:15 UTC)"}},
	}
	for _, testCase := range cases {
		env := WakeProblemEnvelope(now, testCase.problem)
		if env.Trigger != store.TriggerTick || !strings.HasPrefix(env.Text, "[your next-wake · 2027-03-27 21:10 UTC]\n\n") {
			t.Errorf("%s: envelope %+v", testCase.problem.Reason, env)
		}
		for _, want := range testCase.wants {
			if !strings.Contains(env.Text, want) {
				t.Errorf("%s lacks %q:\n%s", testCase.problem.Reason, want, env.Text)
			}
		}
	}
}

// Each egress outcome is one line that says what it is worth to the loop
// (#2046).
func TestEgressEnvelopeSaysWhatEachOutcomeIsWorth(t *testing.T) {
	outcome := func(host, state, by, note string, reach EgressReach) ToldEgress {
		return ToldEgress{EgressOutcome: store.EgressOutcome{Host: host, State: state, By: by, Note: note}, Reach: reach}
	}
	env := EgressEnvelope(time.Date(2026, 12, 25, 17, 0, 0, 0, time.UTC), []ToldEgress{
		outcome("a.example", store.EgressRequestAllowed, "ada", "", EgressOpen),
		outcome("b.example:5432", store.EgressRequestAllowed, "ada", "", EgressNotApplied),
		outcome("c.example", store.EgressRequestAllowed, "ada", "", EgressDelisted),
		outcome("d.example", store.EgressRequestRejected, "ada", "use the mirror", EgressOpen),
		outcome("e.example", store.EgressRequestRejected, "ada", "", EgressOpen),
		outcome("f.example", store.EgressRequestWithdrawn, "", "", EgressOpen),
	})
	want := `[your egress requests · 2026-12-25 17:00 UTC]
What came of the hosts you asked for with request_egress_host:

- a.example: allowed by ada. It is open now.
- b.example:5432: allowed by ada, but the egress proxy has not taken it yet, so it may still answer 403. The hub hands it over again at your next wake.
- c.example: allowed by ada, but taken off the allowlist since. Ask again if you still need it.
- d.example: rejected by ada, with the note "use the mirror". Don't ask for it again: do without it, or tell your owner if you can't.
- e.example: rejected by ada. Don't ask for it again: do without it, or tell your owner if you can't.
- f.example: withdrawn, because you changed team. Ask again if you still need it.`
	if env.Text != want {
		t.Errorf("the note reads\n%s\nwant\n%s", env.Text, want)
	}
}
