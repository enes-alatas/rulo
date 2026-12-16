package managementtoken

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// tokenStore holds tokens by value, as the sqlite store holds them by hash.
type tokenStore struct {
	store.ManagementTokenStore
	byValue map[string]*store.ManagementToken
	touched []int64
}

func (tokens *tokenStore) GetByToken(_ context.Context, token string) (*store.ManagementToken, error) {
	if managementToken, ok := tokens.byValue[token]; ok {
		return managementToken, nil
	}
	return nil, store.ErrNotFound
}

func (tokens *tokenStore) Touch(_ context.Context, id string, at int64) error {
	for _, managementToken := range tokens.byValue {
		if managementToken.ID == id {
			managementToken.LastUsedAt = at
		}
	}
	tokens.touched = append(tokens.touched, at)
	return nil
}

// Verify takes a held token before its end, one minted under the old prefix
// included (ADR-0074), and refuses everything else alike: no shape, the
// operator token's or a loop token's shape, a token never minted or
// revoked, and one at or past its end (ADR-0067).
func TestVerifyTakesOnlyAHeldTokenBeforeItsEnd(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	live, ending, endless := store.NewManagementToken(), store.NewManagementToken(), store.NewManagementToken()
	legacy := store.LegacyManagementTokenPrefix + strings.TrimPrefix(store.NewManagementToken(), store.ManagementTokenPrefix)
	tokens := &tokenStore{byValue: map[string]*store.ManagementToken{
		live:    {ID: "manage_1", Name: "watcher", Scopes: []string{ScopeRead, ScopeRun}, ExpiresAt: now.UnixMilli() + 1},
		ending:  {ID: "manage_2", Name: "ended", ExpiresAt: now.UnixMilli()},
		endless: {ID: "manage_3", Name: "endless"},
		legacy:  {ID: "manage_4", Name: "minted on v0.9"},
	}}
	ctx := context.Background()
	checker := &Checker{Tokens: tokens, Now: func() time.Time { return now }}
	for _, token := range []string{live, endless, legacy} {
		got, err := checker.Verify(ctx, token)
		want := tokens.byValue[token]
		if err != nil || !reflect.DeepEqual(got, Identity{ID: want.ID, Name: want.Name, Scopes: want.Scopes}) {
			t.Fatalf("Verify(%s's token) = %+v, %v", tokens.byValue[token].Name, got, err)
		}
	}
	if len(tokens.touched) != 3 || tokens.touched[0] != now.UnixMilli() {
		t.Fatalf("uses recorded %v, want three at %d", tokens.touched, now.UnixMilli())
	}
	refused := map[string]string{
		"past its end":   ending,
		"never minted":   store.NewManagementToken(),
		"empty":          "",
		"a loop token's": store.NewHubMCPToken(),
		"the prefix":     store.ManagementTokenPrefix,
		"the old prefix": store.LegacyManagementTokenPrefix,
		"padded":         live + "x",
		"in a sentence":  "token " + live,
	}
	for name, token := range refused {
		if got, err := checker.Verify(ctx, token); !errors.Is(err, ErrRefused) || !reflect.DeepEqual(got, Identity{}) {
			t.Errorf("Verify(%s) = %+v, %v; want ErrRefused", name, got, err)
		}
	}
	if len(tokens.touched) != 3 {
		t.Fatalf("a refused token recorded a use: %v", tokens.touched)
	}
	if actor := (Identity{ID: "manage_1", Name: "watcher"}).Actor(); actor != "manage:watcher#manage_1" {
		t.Fatalf("Actor = %q", actor)
	}
}

// A token's calls within a minute of its last recorded use write nothing:
// Verify leaves Touch out, so they don't each take the database's write
// lock (ADR-0067).
func TestVerifyWritesAUseOnceAMinute(t *testing.T) {
	minted := store.NewManagementToken()
	tokens := &tokenStore{byValue: map[string]*store.ManagementToken{minted: {ID: "manage_1", Name: "watcher"}}}
	clock := time.UnixMilli(1_000_000)
	checker := &Checker{Tokens: tokens, Now: func() time.Time { return clock }}
	for _, step := range []struct {
		after   time.Duration
		touched int
	}{{0, 1}, {30 * time.Second, 1}, {59 * time.Second, 1}, {60 * time.Second, 2}, {61 * time.Second, 2}} {
		clock = time.UnixMilli(1_000_000).Add(step.after)
		if _, err := checker.Verify(context.Background(), minted); err != nil {
			t.Fatal(err)
		}
		if len(tokens.touched) != step.touched {
			t.Fatalf("a call %v on: %d uses written, want %d", step.after, len(tokens.touched), step.touched)
		}
	}
}

// A mint's scopes come back each once, in Scopes' order; a mint naming
// none, or a scope there isn't, is refused (ADR-0067).
func TestParseScopesKeepsKnownScopesInOrder(t *testing.T) {
	got, err := ParseScopes([]string{ScopeCredentials, ScopeRead, ScopeCredentials})
	if err != nil || !reflect.DeepEqual(got, []string{ScopeRead, ScopeCredentials}) {
		t.Fatalf("ParseScopes(credentials, read, credentials) = %v, %v; want read, credentials", got, err)
	}
	for name, names := range map[string][]string{
		"none":       nil,
		"empty":      {},
		"unknown":    {ScopeRead, "admin"},
		"blank":      {""},
		"wrong case": {"Read"},
		"two in one": {"read,run"},
		"padded":     {" read"},
	} {
		if got, err := ParseScopes(names); err == nil {
			t.Errorf("ParseScopes(%s: %q) = %v, want refused", name, names, got)
		}
	}
}

// A token minted before scopes is told apart from one minted with them,
// and has none of them.
func TestATokenMintedBeforeScopesHasNone(t *testing.T) {
	before := Identity{ID: "manage_1", Name: "older"}
	if !before.MintedBeforeScopes() || before.Has(ScopeRead) || before.Has(ScopeRun) {
		t.Fatalf("a token minted before scopes: before=%v read=%v run=%v", before.MintedBeforeScopes(), before.Has(ScopeRead), before.Has(ScopeRun))
	}
	reader := Identity{ID: "manage_2", Name: "reader", Scopes: []string{ScopeRead}}
	if reader.MintedBeforeScopes() || !reader.Has(ScopeRead) || reader.Has(ScopeRun) {
		t.Fatalf("a read token: before=%v read=%v run=%v", reader.MintedBeforeScopes(), reader.Has(ScopeRead), reader.Has(ScopeRun))
	}
}
