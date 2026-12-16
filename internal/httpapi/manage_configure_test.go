package httpapi

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// A loop a management token creates is owned by the token's owner on each
// surface where the user who minted it is linked to an allowed sender, and
// elsewhere keeps what a loop made in the control room gets: the hub's
// default owner on Telegram and none on Slack. Where it isn't the token's
// owner, the choice says so and why, naming no chat id (ADR-0067, #1912).
func TestACreatedLoopsOwnerIsTheTokensOwnerWhereLinked(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, sender := range []*store.TGSender{{TGUserID: 101, Username: "fleetowner"}, {TGUserID: 202, Username: "ada"},
		{TGUserID: 303, Username: "bea"}} {
		sender.Status = "pending"
		if err := db.TGSenders().Create(ctx, sender); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{101, 202} {
		if err := db.TGSenders().SetStatus(ctx, id, store.SenderAllowed, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SlackSenders().Create(ctx, &store.SlackSender{SlackUserID: "UADA", Username: "ada", Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SlackSenders().SetStatus(ctx, "UADA", store.SenderAllowed, 1); err != nil {
		t.Fatal(err)
	}
	for _, user := range []*store.User{{ID: "u-ada", Name: "ada", Role: store.RoleOwner},
		{ID: "u-bea", Name: "bea", Role: store.RoleAdmin}, {ID: "u-cy", Name: "cy", Role: store.RoleAdmin}} {
		if err := db.Users().Create(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	link := func(userID, surface, person string) {
		t.Helper()
		code := userID + surface
		if err := db.UserLinks().SetCode(ctx, userID, surface, code, 1000); err != nil {
			t.Fatal(err)
		}
		if err := db.UserLinks().Claim(ctx, code, &store.LinkConfirmation{Person: person, Username: person, ExpiresAt: 1000}, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := db.UserLinks().Confirm(ctx, person, 20); err != nil {
			t.Fatal(err)
		}
	}
	link("u-ada", store.SurfaceTelegram, store.TGPerson(202))
	link("u-ada", store.SurfaceSlack, store.SlackPerson("UADA"))
	link("u-bea", store.SurfaceTelegram, store.TGPerson(303))
	// a confirmed link allows its sender; bea's is blocked since
	if err := db.TGSenders().SetStatus(ctx, 303, store.SenderBlocked, 30); err != nil {
		t.Fatal(err)
	}
	server := &Server{Store: db}

	for _, row := range []struct {
		name, ownerUserID string
		telegramOwner     int64
		slackOwner        string
		want              ownerChoice
		why               string
	}{
		{"the operator token's", "", 101, "", ownerChoice{Telegram: ownerFromHub, Slack: ownerNone}, "operator token"},
		{"a user linked on both", "u-ada", 202, "UADA", ownerChoice{Telegram: ownerFromToken, Slack: ownerFromToken}, ""},
		{"a user linked to a blocked sender", "u-bea", 101, "", ownerChoice{Telegram: ownerFromHub, Slack: ownerNone}, "no allowed linked sender"},
		{"a user linked nowhere", "u-cy", 101, "", ownerChoice{Telegram: ownerFromHub, Slack: ownerNone}, "no allowed linked sender"},
	} {
		who := &caller{manager: &managementtoken.Identity{ID: "manage_1", Name: "builder", OwnerUserID: row.ownerUserID}}
		loopRecord := &store.Loop{Name: "newbie", OwnerTGUserID: server.defaultOwnerID(ctx)}
		server.ownedByTokenOwner(context.WithValue(ctx, callerKey{}, who), loopRecord)
		if loopRecord.OwnerTGUserID != row.telegramOwner || loopRecord.OwnerSlackUserID != row.slackOwner {
			t.Errorf("%s token's loop is owned by %d on Telegram and %q on Slack, want %d and %q",
				row.name, loopRecord.OwnerTGUserID, loopRecord.OwnerSlackUserID, row.telegramOwner, row.slackOwner)
		}
		if who.owner == nil || who.owner.Telegram != row.want.Telegram || who.owner.Slack != row.want.Slack {
			t.Errorf("%s token's owner choice = %+v, want %+v", row.name, who.owner, row.want)
			continue
		}
		if row.why == "" && who.owner.Note != "" || row.why != "" && !strings.Contains(who.owner.Note, row.why) {
			t.Errorf("%s token's owner note = %q, want one saying %q", row.name, who.owner.Note, row.why)
		}
		for _, id := range []string{"101", "202", "303", "UADA"} {
			if strings.Contains(who.owner.Note, id) {
				t.Errorf("%s token's owner note %q names a chat id", row.name, who.owner.Note)
			}
		}
	}
}
