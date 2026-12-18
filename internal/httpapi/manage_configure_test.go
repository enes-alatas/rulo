package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/managementtoken"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// A new loop is owned by a user (ADR-0075): the one the create names, else
// the signed-in user, else the user who minted the management token, else
// the hub's earliest owner-role user. A create with a token learns which,
// and a name that isn't a user is refused.
func TestANewLoopsOwnerIsAUser(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	users := map[string]*store.User{}
	for _, user := range []*store.User{{ID: "u-ada", Name: "ada", Role: store.RoleOwner, CreatedAt: 20},
		{ID: "u-zed", Name: "zed", Role: store.RoleOwner, CreatedAt: 10},
		{ID: "u-bea", Name: "bea", Role: store.RoleAdmin, CreatedAt: 5}} {
		if err := db.Users().Create(ctx, user); err != nil {
			t.Fatal(err)
		}
		users[user.ID] = user
	}
	server := &Server{Store: db}
	token := func(ownerUserID string) *caller {
		return &caller{manager: &managementtoken.Identity{ID: "manage_1", Name: "builder", OwnerUserID: ownerUserID}}
	}

	for _, row := range []struct {
		name   string
		who    *caller
		named  string
		want   string
		choice *ownerChoice
	}{
		{"the signed-in user", &caller{user: users["u-bea"]}, "", "u-bea", nil},
		{"a user the create names", &caller{user: users["u-bea"]}, "ada", "u-ada", nil},
		{"the operator token", &caller{}, "", "u-zed", &ownerChoice{User: "zed", From: ownerFromHub}},
		{"a management token's minter", token("u-bea"), "", "u-bea", &ownerChoice{User: "bea", From: ownerFromToken}},
		{"a management token the operator token minted", token(""), "", "u-zed", &ownerChoice{User: "zed", From: ownerFromHub}},
	} {
		owner, refusal := server.newLoopOwner(context.WithValue(ctx, callerKey{}, row.who), row.named)
		if refusal != nil {
			t.Errorf("%s: refused: %s", row.name, refusal.msg)
			continue
		}
		if owner.ID != row.want {
			t.Errorf("%s: owner = %s, want %s", row.name, owner.ID, row.want)
		}
		switch {
		case row.choice == nil && row.who.owner != nil:
			t.Errorf("%s: owner choice = %+v, want none", row.name, row.who.owner)
		case row.choice != nil && (row.who.owner == nil || row.who.owner.User != row.choice.User || row.who.owner.From != row.choice.From):
			t.Errorf("%s: owner choice = %+v, want %+v", row.name, row.who.owner, row.choice)
		case row.choice != nil && (row.choice.From == ownerFromHub) != strings.Contains(row.who.owner.Note, "operator token"):
			t.Errorf("%s: owner note = %q", row.name, row.who.owner.Note)
		}
	}

	_, refusal := server.newLoopOwner(context.WithValue(ctx, callerKey{}, &caller{}), "nobody")
	if refusal == nil || refusal.status != 400 || refusal.code != codeUnknownUser {
		t.Errorf("a name that isn't a user: refusal = %+v, want a 400 %s", refusal, codeUnknownUser)
	}
}

// A loop the operator token creates goes to the hub's earliest owner, and
// its change record says so, as create_loop's answer does (ADR-0075).
func TestAnOperatorTokenCreateNotesItsOwnerOnTheRecord(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Users().Create(ctx, &store.User{ID: "u-zed", Name: "zed", Role: store.RoleOwner, CreatedAt: 10}); err != nil {
		t.Fatal(err)
	}
	loopRecord := store.Loop{ID: "l-ember", Name: "ember", Runtime: store.RuntimeBare, Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed, CreatedAt: 1, UpdatedAt: 1}
	if err := db.Loops().Create(ctx, &loopRecord); err != nil {
		t.Fatal(err)
	}
	server := &Server{Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	request := httptest.NewRequest("POST", "/api/loops", nil).WithContext(context.WithValue(ctx, callerKey{}, &caller{}))

	if _, refusal := server.newLoopOwner(request.Context(), ""); refusal != nil {
		t.Fatalf("refused: %s", refusal.msg)
	}
	server.recordChange(request, store.LoopChangeCreate, &loopRecord)

	changes, err := db.LoopChanges().List(ctx, store.LoopChangeFilter{LoopID: loopRecord.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || !strings.Contains(changes[0].Note, "operator token") || !strings.Contains(changes[0].Note, "earliest owner") {
		t.Fatalf("change record = %+v, want one create noting the operator token's owner", changes)
	}
}
