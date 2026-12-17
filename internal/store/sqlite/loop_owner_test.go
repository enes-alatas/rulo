package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// openBefore makes a database at path with every migration before version
// applied, and none from it on, so a test can write rows in the shape an
// older hub left them and then Open it.
func openBefore(t *testing.T, path, version string) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	if _, err := raw.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	names, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name >= version {
			break
		}
		body, err := fs.ReadFile(migrationsFS, "migrations/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(string(body)); err != nil {
			t.Fatalf("migration %s: %v", name, err)
		}
		if _, err := raw.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, name); err != nil {
			t.Fatal(err)
		}
	}
	return raw
}

// linkAs links person to userID as a person does, by a code and its YES
// (ADR-0051), in the Slack workspace team for a Slack person.
func linkAs(t *testing.T, db *DB, userID, person, team string) {
	t.Helper()
	ctx := context.Background()
	links := db.UserLinks()
	surface := store.PersonSurface(person)
	if err := links.SetCode(ctx, userID, surface, "code-"+person, 1000); err != nil {
		t.Fatal(err)
	}
	if err := links.Claim(ctx, "code-"+person, &store.LinkConfirmation{Person: person, TeamID: team, ExpiresAt: 2000}, 500); err != nil {
		t.Fatal(err)
	}
	if _, err := links.Confirm(ctx, person, 500); err != nil {
		t.Fatal(err)
	}
}

func createUsers(t *testing.T, db *DB, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := db.Users().Create(context.Background(), &store.User{ID: "u-" + name, Name: name, Role: store.RoleMember,
			PasswordHash: "x", CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
}

func getLoop(t *testing.T, db *DB, id string) *store.Loop {
	t.Helper()
	loopRecord, err := db.Loops().Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return loopRecord
}

// An upgrade keeps every loop writing to the person it wrote to before
// (ADR-0075): an owning account linked to a user makes that
// user the owner, one linked to nobody stays as an unclaimed owner, and an
// account that isn't on the loop's surface goes. The chat each had
// captured stays theirs.
func TestTheUpgradeKeepsEachLoopsPerson(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	raw := openBefore(t, path, "0095_loop_owner_user.sql")
	for _, stmt := range []string{
		`INSERT INTO users (id, name, role, password_hash, created_at) VALUES
			('u-ada', 'ada', 'member', 'x', 1), ('u-bo', 'bo', 'member', 'x', 1)`,
		`INSERT INTO user_links (user_id, surface, person, created_at) VALUES
			('u-ada', 'telegram', 'tg:11', 1), ('u-bo', 'slack', 'slack:U22', 1)`,
		`INSERT INTO tg_senders (tg_user_id, status, created_at, updated_at) VALUES (11, 'allowed', 1, 1), (33, 'allowed', 1, 1)`,
		`INSERT INTO slack_senders (slack_user_id, team_id, status, created_at, updated_at) VALUES
			('U22', 'T1', 'allowed', 1, 1), ('U44', 'T1', 'allowed', 1, 1)`,
		`INSERT INTO loops (id, name, created_at, updated_at, tg_bot_token, owner_tg_user_id, owner_dm_chat_id) VALUES
			('linked-tg', 'linked-tg', 1, 1, 'tg-synthetic-1', 11, 111),
			('unclaimed-tg', 'unclaimed-tg', 1, 1, 'tg-synthetic-2', 33, 333)`,
		`INSERT INTO loops (id, name, created_at, updated_at, slack_bot_token, slack_team_id,
				owner_tg_user_id, owner_dm_chat_id, owner_slack_user_id, owner_slack_dm_channel) VALUES
			('linked-slack', 'linked-slack', 1, 1, 'xoxb-synthetic-1', 'T1', 11, 111, 'U22', 'D22'),
			('unclaimed-slack', 'unclaimed-slack', 1, 1, 'xoxb-synthetic-2', 'T1', 0, 0, 'U44', 'D44')`,
		`INSERT INTO loops (id, name, created_at, updated_at, owner_slack_user_id, owner_slack_dm_channel) VALUES
			('no-surface', 'no-surface', 1, 1, 'U22', 'D22')`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("seeding the old shape: %v", err)
		}
	}
	raw.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, want := range []struct {
		id, user  string
		tgUserID  int64
		chat      int64
		slackUser string
		channel   string
		unclaimed bool
	}{
		{id: "linked-tg", user: "u-ada", tgUserID: 11, chat: 111},
		{id: "unclaimed-tg", tgUserID: 33, chat: 333, unclaimed: true},
		{id: "linked-slack", user: "u-bo", slackUser: "U22", channel: "D22"},
		{id: "unclaimed-slack", slackUser: "U44", channel: "D44", unclaimed: true},
		{id: "no-surface"},
	} {
		got := getLoop(t, db, want.id)
		if got.OwnerUserID != want.user || got.OwnerTGUserID != want.tgUserID || got.OwnerDMChatID != want.chat ||
			got.OwnerSlackUserID != want.slackUser || got.OwnerSlackDMChannel != want.channel ||
			got.OwnerUnclaimed() != want.unclaimed || got.OwnerReach != "" {
			t.Errorf("%s after the upgrade: user %q tg %d chat %d slack %q channel %q unclaimed %v reach %q; want %+v",
				want.id, got.OwnerUserID, got.OwnerTGUserID, got.OwnerDMChatID, got.OwnerSlackUserID,
				got.OwnerSlackDMChannel, got.OwnerUnclaimed(), got.OwnerReach, want)
		}
	}
	// the Slack loop's Telegram owner is gone from the row, not just unread
	var leftover int64
	if err := db.db.QueryRow(`SELECT owner_tg_user_id FROM loops WHERE id='linked-slack'`).Scan(&leftover); err != nil || leftover != 0 {
		t.Errorf("the Slack loop still holds Telegram owner %d (%v)", leftover, err)
	}
}

// An owner user is reached through their link on the loop's surface, as
// it stands at each read (ADR-0075): a blocked sender,
// no link, or a Slack link in another workspace leaves them unreachable,
// with the reason, and a new person never inherits the last one's chat.
func TestAnOwnerUserIsReachedThroughTheirLink(t *testing.T) {
	db, ctx := openSlackTestDB(t)
	createUsers(t, db, "ada", "bo")
	if err := db.Loops().Create(ctx, &store.Loop{ID: "tg", Name: "teller", Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed, Runtime: store.RuntimeBare,
		TGBotToken: "tg-synthetic", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	loops := db.Loops()
	if err := loops.SetOwnerUser(ctx, "tg", "u-ada", 2); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "tg"); got.OwnerUserID != "u-ada" || got.OwnerReach != store.OwnerNoLink || got.OwnerConfigured() {
		t.Fatalf("an owner with no Telegram link: %+v", got)
	}

	linkAs(t, db, "u-ada", store.TGPerson(11), "")
	if err := loops.SetOwnerDMChat(ctx, "tg", 11, 111, 3); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "tg"); got.OwnerTGUserID != 11 || got.OwnerDMChatID != 111 || got.OwnerReach != "" {
		t.Fatalf("an owner linked on Telegram: tg %d chat %d reach %q", got.OwnerTGUserID, got.OwnerDMChatID, got.OwnerReach)
	}

	if err := db.TGSenders().SetStatus(ctx, 11, store.SenderBlocked, 4); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "tg"); got.OwnerUserID != "u-ada" || got.OwnerReach != store.OwnerBlocked || got.OwnerTGUserID != 0 {
		t.Fatalf("an owner whose sender is blocked: user %q reach %q tg %d", got.OwnerUserID, got.OwnerReach, got.OwnerTGUserID)
	}
	if err := db.TGSenders().SetStatus(ctx, 11, store.SenderAllowed, 5); err != nil {
		t.Fatal(err)
	}

	// a relink reaches the new account, and not through the old chat
	linkAs(t, db, "u-ada", store.TGPerson(12), "")
	if got := getLoop(t, db, "tg"); got.OwnerTGUserID != 12 || got.OwnerDMChatID != 0 {
		t.Fatalf("after a relink: tg %d chat %d, want 12 and no chat", got.OwnerTGUserID, got.OwnerDMChatID)
	}

	// removing the link leaves the ownership, unreachable here
	if _, err := db.UserLinks().Delete(ctx, "u-ada", store.SurfaceTelegram, 6); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "tg"); got.OwnerUserID != "u-ada" || got.OwnerReach != store.OwnerNoLink {
		t.Fatalf("after the owner's link went: user %q reach %q", got.OwnerUserID, got.OwnerReach)
	}

	// a Slack loop in T0TEAM, owned by a user linked in another workspace
	identity := store.SlackIdentity{AppToken: "xapp-synthetic", BotToken: "xoxb-synthetic", BotUserID: "U0BOT",
		BotName: "slacker", TeamID: "T0TEAM", TeamName: "Acme"}
	if _, err := loops.Edit(ctx, "l1", store.LoopEdit{Slack: &identity, UpdatedAt: 7}); err != nil {
		t.Fatal(err)
	}
	linkAs(t, db, "u-bo", store.SlackPerson("U0BO"), "T0OTHER")
	if err := loops.SetOwnerUser(ctx, "l1", "u-bo", 8); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "l1"); got.OwnerReach != store.OwnerOtherWorkspace || got.OwnerSlackUserID != "" {
		t.Fatalf("an owner linked in another workspace: reach %q slack %q", got.OwnerReach, got.OwnerSlackUserID)
	}

	// and a removed user leaves their loops with no owner
	if err := db.Users().Delete(ctx, "u-ada"); err != nil {
		t.Fatal(err)
	}
	if got := getLoop(t, db, "tg"); got.OwnerUserID != "" || got.OwnerConfigured() {
		t.Fatalf("after its owner was removed: user %q", got.OwnerUserID)
	}
}

// An unclaimed owner's claim passes to the user who links the account,
// and ends when its sender is blocked or deleted; a user's ownership is
// not a claim and stays (ADR-0075).
func TestAnUnclaimedOwnersClaim(t *testing.T) {
	db, ctx := openSlackTestDB(t)
	createUsers(t, db, "ada", "bo")
	for _, loopRecord := range []*store.Loop{
		{ID: "held", Name: "held", OwnerTGUserID: 33, OwnerDMChatID: 333},
		{ID: "claimed", Name: "claimed", OwnerTGUserID: 55},
		{ID: "owned", Name: "owned"},
	} {
		loopRecord.Status, loopRecord.WorkspaceMode, loopRecord.Pacing, loopRecord.Runtime =
			store.StatusActive, store.WorkspaceNone, store.PacingFixed, store.RuntimeBare
		if err := db.Loops().Create(ctx, loopRecord); err != nil {
			t.Fatal(err)
		}
	}
	linkAs(t, db, "u-bo", store.TGPerson(55), "")
	// 55 was linked after the loop took it, so bo owns that loop now
	if got := getLoop(t, db, "claimed"); got.OwnerUserID != "u-bo" {
		t.Fatalf("a link to an unclaimed owner's account: user %q", got.OwnerUserID)
	}
	if err := db.Loops().SetOwnerUser(ctx, "owned", "u-bo", 2); err != nil {
		t.Fatal(err)
	}

	if got := getLoop(t, db, "held"); !got.OwnerUnclaimed() || got.OwnerTGUserID != 33 {
		t.Fatalf("held before any link: unclaimed %v tg %d", got.OwnerUnclaimed(), got.OwnerTGUserID)
	}
	linkAs(t, db, "u-ada", store.TGPerson(33), "")
	if got := getLoop(t, db, "held"); got.OwnerUserID != "u-ada" || got.OwnerTGUserID != 33 || got.OwnerDMChatID != 333 {
		t.Fatalf("held once 33 linked: user %q tg %d chat %d, want ada reaching 33 in the same chat",
			got.OwnerUserID, got.OwnerTGUserID, got.OwnerDMChatID)
	}

	if err := db.Loops().Create(ctx, &store.Loop{ID: "stray", Name: "stray", Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed, Runtime: store.RuntimeBare, OwnerTGUserID: 77}); err != nil {
		t.Fatal(err)
	}
	for _, person := range []string{store.TGPerson(77), store.TGPerson(55)} {
		if err := db.Loops().DropClaims(ctx, person, 3); err != nil {
			t.Fatal(err)
		}
	}
	if got := getLoop(t, db, "stray"); got.OwnerConfigured() || got.OwnerUserID != "" {
		t.Fatalf("stray after 77 was blocked: tg %d user %q", got.OwnerTGUserID, got.OwnerUserID)
	}
	if got := getLoop(t, db, "owned"); got.OwnerUserID != "u-bo" {
		t.Fatalf("a user's ownership ended with a claim drop: user %q", got.OwnerUserID)
	}
}
