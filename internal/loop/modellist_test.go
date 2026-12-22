package loop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/claude"
	"github.com/enes-alatas/rulo/internal/store"
)

// listsFixture is a ModelLists over a store holding the default login and
// ada, each signed in with a synthetic token. answer is what the stand-in
// API gives each read; tokens records the token each read carried.
type listsFixture struct {
	lists  *ModelLists
	store  store.Store
	answer func(token string) ([]claude.APIModel, error)
	tokens []string
}

func newListsFixture(t *testing.T) *listsFixture {
	t.Helper()
	fixture := &listsFixture{store: openStore(t)}
	setAccount(t, fixture.store, store.DefaultClaudeLogin, store.CloudAccount{Token: "sk-ant-oat01-fixture-default"})
	setAccount(t, fixture.store, "ada", store.CloudAccount{Token: "sk-ant-oat01-fixture-ada"})
	fixture.answer = func(string) ([]claude.APIModel, error) {
		return []claude.APIModel{{ID: "claude-opus-9-1", DisplayName: "Claude Opus 9.1", MaxInputTokens: 2_000_000, Lifecycle: "active"}}, nil
	}
	fixture.lists = NewModelLists(fixture.store, func(_ context.Context, token string) ([]claude.APIModel, error) {
		fixture.tokens = append(fixture.tokens, token)
		return fixture.answer(token)
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { listedWindows.set(nil) })
	return fixture
}

func (fixture *listsFixture) view(t *testing.T) (bool, []LoginModelList) {
	t.Helper()
	on, view, err := fixture.lists.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return on, view
}

// Each login's list is read with that login's own token and kept under
// its name, the default first; a model the release's price table has is
// marked priced.
func TestEachLoginsListIsReadWithItsOwnToken(t *testing.T) {
	ctx := context.Background()
	fixture := newListsFixture(t)
	fixture.answer = func(token string) ([]claude.APIModel, error) {
		if strings.HasSuffix(token, "-ada") {
			return []claude.APIModel{{ID: "claude-haiku-5-5", DisplayName: "Claude Haiku 5.5", MaxInputTokens: 1_000_000}}, nil
		}
		return []claude.APIModel{{ID: "claude-opus-9-1", DisplayName: "Claude Opus 9.1", MaxInputTokens: 2_000_000}}, nil
	}
	for _, login := range []string{"", "ada"} {
		if _, err := fixture.lists.Read(ctx, login); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"sk-ant-oat01-fixture-default", "sk-ant-oat01-fixture-ada"}; fmt.Sprint(fixture.tokens) != fmt.Sprint(want) {
		t.Errorf("the reads carried %v, want %v", fixture.tokens, want)
	}
	on, view := fixture.view(t)
	if !on || len(view) != 2 || view[0].Name != "default" || view[1].Name != "ada" {
		t.Fatalf("view = %v, %+v; want on, default then ada", on, view)
	}
	if got := view[0].Models; len(got) != 1 || got[0].ID != "claude-opus-9-1" || got[0].ContextWindow != 2_000_000 || got[0].Priced {
		t.Errorf("default's models = %+v, want claude-opus-9-1, 2M, unpriced", got)
	}
	if got := view[1].Models; len(got) != 1 || got[0].ID != "claude-haiku-5-5" || !got[0].Priced {
		t.Errorf("ada's models = %+v, want claude-haiku-5-5, priced", got)
	}
	if view[0].ReadAt == 0 || view[0].Error != "" || view[0].Checked != store.LoginCheckedStored {
		t.Errorf("default's entry = %+v, want read, no error, checked stored", view[0])
	}
	if _, err := fixture.lists.Read(ctx, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("reading a login the hub doesn't hold: %v, want ErrNotFound", err)
	}
}

// A read that fails keeps the last good list and its time, and says why
// in a fixed code; a signed-out login is never sent to the API.
func TestAFailedReadKeepsTheLastGoodList(t *testing.T) {
	ctx := context.Background()
	fixture := newListsFixture(t)
	good, err := fixture.lists.Read(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("listing models: /v1/models answered 401: %w", claude.ErrModelsRefused), store.ModelListRefused},
		{errors.New("listing models: /v1/models answered 529"), store.ModelListUnreachable},
	} {
		fixture.answer = func(string) ([]claude.APIModel, error) { return nil, failure.err }
		record, err := fixture.lists.Read(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		if record.Error != failure.code || record.ReadAt != good.ReadAt || len(record.Models) != 1 {
			t.Errorf("after %v: %+v, want %s with the good read's list and time", failure.err, record, failure.code)
		}
	}
	setAccount(t, fixture.store, "ada", store.CloudAccount{})
	reads := len(fixture.tokens)
	record, err := fixture.lists.Read(ctx, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if record.Error != store.ModelListSignedOut || len(fixture.tokens) != reads {
		t.Errorf("a signed-out login: %+v after %d calls, want signed_out and no call", record, len(fixture.tokens)-reads)
	}
}

// The list is Anthropic's, so the hub keeps only what it can check: an
// id of a model's shape, once, not retired, with a plain one-line name
// and a plausible window.
func TestAListKeepsOnlyCheckedModels(t *testing.T) {
	now := time.Date(2027, 1, 23, 0, 0, 0, 0, time.UTC)
	kept := checkedModels([]claude.APIModel{
		{ID: "claude-opus-9-1", DisplayName: "Claude\nOpus\t9.1\x00", MaxInputTokens: 2_000_000},
		{ID: "claude-opus-9-1", DisplayName: "again"},
		{ID: "--dangerously-skip-permissions", DisplayName: "flag"},
		{ID: "claude opus", DisplayName: "space"},
		{ID: "Claude-Upper", DisplayName: "upper"},
		{ID: "claude-old", Lifecycle: "deprecated", RetiresAt: "2027-01-22T20:00:00Z"},
		{ID: "claude-going", Lifecycle: "deprecated", RetiresAt: "2027-02-22T20:00:00Z", MaxInputTokens: 1 << 40},
		{ID: "claude-nameless", DisplayName: " \n "},
		{ID: "claude-masked", DisplayName: "Claude\u200b Masked\u202e1.9"},
	}, now)
	want := []store.ListedModel{
		{ID: "claude-opus-9-1", DisplayName: "Claude Opus 9.1", ContextWindow: 2_000_000},
		{ID: "claude-going", DisplayName: "claude-going", ContextWindow: 0},
		{ID: "claude-nameless", DisplayName: "claude-nameless", ContextWindow: 0},
		{ID: "claude-masked", DisplayName: "Claude Masked1.9", ContextWindow: 0},
	}
	if fmt.Sprint(kept) != fmt.Sprint(want) {
		t.Errorf("kept %+v\nwant %+v", kept, want)
	}
	long := strings.Repeat("ü", 300)
	if got := plainName(long, "id"); len([]rune(got)) != maxListedNameLength {
		t.Errorf("a long name keeps %d runes, want %d", len([]rune(got)), maxListedNameLength)
	}
}

// A model the release's context table lacks takes its listed window, so
// its loop shows a percentage with no release; the table wins where it
// has the model, and turning the lists off takes the listed windows away.
func TestAListedWindowFillsTheContextTable(t *testing.T) {
	ctx := context.Background()
	fixture := newListsFixture(t)
	fixture.answer = func(string) ([]claude.APIModel, error) {
		return []claude.APIModel{
			{ID: "claude-opus-9-1", MaxInputTokens: 2_000_000},
			{ID: "claude-haiku-4-5", MaxInputTokens: 5_000_000},
		}, nil
	}
	if ContextLimit("claude-opus-9-1") != 0 {
		t.Fatal("claude-opus-9-1 has a window before any read")
	}
	if _, err := fixture.lists.Read(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if got := ContextLimit("claude-opus-9-1"); got != 2_000_000 {
		t.Errorf("a listed model's window = %d, want 2000000", got)
	}
	if got := ContextLimit("claude-haiku-4-5"); got != 200_000 {
		t.Errorf("a model the table has = %d, want the table's 200000", got)
	}
	if err := fixture.lists.SetOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := ContextLimit("claude-opus-9-1"); got != 0 {
		t.Errorf("with the lists off, a listed model's window = %d, want unknown", got)
	}
	on, view := fixture.view(t)
	if on || len(view) != 0 {
		t.Errorf("with the lists off the view is %v, %+v; want off and no list", on, view)
	}
	if _, err := fixture.lists.Read(ctx, ""); !errors.Is(err, ErrModelListsOff) {
		t.Errorf("a read with the lists off: %v, want ErrModelListsOff", err)
	}
	if err := fixture.lists.SetOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := ContextLimit("claude-opus-9-1"); got != 2_000_000 {
		t.Errorf("turned back on, the kept list's window = %d, want 2000000", got)
	}
}

// The daily look reads a login whose last good read is a day old, and
// tries a failing one again at most hourly.
func TestTheDailyLookReadsOnlyWhatIsDue(t *testing.T) {
	ctx := context.Background()
	fixture := newListsFixture(t)
	start := time.Now()
	fixture.lists.readDue(ctx, start)
	if len(fixture.tokens) != 2 {
		t.Fatalf("the first look made %d reads, want one per login", len(fixture.tokens))
	}
	fixture.lists.readDue(ctx, start.Add(23*time.Hour))
	if len(fixture.tokens) != 2 {
		t.Errorf("a look within the day made %d reads, want none", len(fixture.tokens)-2)
	}
	fixture.answer = func(string) ([]claude.APIModel, error) { return nil, errors.New("down") }
	fixture.lists.readDue(ctx, start.Add(25*time.Hour))
	fixture.lists.readDue(ctx, start.Add(25*time.Hour+30*time.Minute))
	if len(fixture.tokens) != 4 {
		t.Errorf("a day on, two looks half an hour apart made %d reads, want one per login", len(fixture.tokens)-2)
	}
	fixture.lists.readDue(ctx, start.Add(26*time.Hour+time.Minute))
	if len(fixture.tokens) != 6 {
		t.Errorf("an hour after a failed read the look made %d reads, want one per login", len(fixture.tokens)-4)
	}
}

// A list belongs to the login it was read for. Signed out, the login
// keeps it; removed and added again under its name, or signed in to
// another account, it reads as never read, and its windows go too.
func TestAListIsOnlyItsOwnLogins(t *testing.T) {
	ctx := context.Background()
	fixture := newListsFixture(t)
	ada := func() LoginModelList {
		t.Helper()
		_, view := fixture.view(t)
		for _, entry := range view {
			if entry.Name == "ada" {
				return entry
			}
		}
		t.Fatal("ada has no entry")
		return LoginModelList{}
	}
	signIn := func(account string) {
		setAccount(t, fixture.store, "ada", store.CloudAccount{Token: "sk-ant-oat01-fixture-ada", AccountUUID: account})
	}
	signIn("00000000-0000-4000-8000-00000000000a")
	if _, err := fixture.lists.Read(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	setAccount(t, fixture.store, "ada", store.CloudAccount{})
	if got := ada(); got.ReadAt == 0 || len(got.Models) != 1 {
		t.Errorf("signed out: %+v, want the list kept", got)
	}
	signIn("00000000-0000-4000-8000-00000000000b")
	if got := ada(); got.ReadAt != 0 || len(got.Models) != 0 {
		t.Errorf("signed in to another account: %+v, want never read", got)
	}

	signIn("00000000-0000-4000-8000-00000000000a")
	if _, err := fixture.lists.Read(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.ClaudeLogins().Delete(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.ClaudeLogins().Create(ctx, &store.ClaudeLogin{Name: "ada", CreatedAt: 2,
		Account: store.CloudAccount{Token: "sk-ant-oat01-fixture-ada", AccountUUID: "00000000-0000-4000-8000-00000000000a"}}); err != nil {
		t.Fatal(err)
	}
	if got := ada(); got.ReadAt != 0 || len(got.Models) != 0 {
		t.Errorf("removed and added again: %+v, want never read", got)
	}
	if _, err := fixture.lists.Read(ctx, ""); err != nil { // learns the windows again
		t.Fatal(err)
	}
	fixture.answer = func(string) ([]claude.APIModel, error) { return nil, errors.New("down") }
	if got, _ := fixture.lists.Read(ctx, "ada"); got.ReadAt != 0 || len(got.Models) != 0 {
		t.Errorf("a failed first read of the new login: %+v, want nothing of the old one's", got)
	}
}
