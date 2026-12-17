// Package managementtoken checks the token an operator's agent presents to the
// hub (ADR-0067). The token is a credential of its own: it is never the
// operator token, a user's session or a loop token, and no route of the
// operator API takes it. The management MCP (#1404) is the one place
// that calls Verify.
package managementtoken

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// DefaultLife is how long a token lasts when its owner picks no end at mint
// (ADR-0067, the operator's decision of 2026-11-08).
const DefaultLife = 90 * 24 * time.Hour

// ErrRefused is every reason a token is not taken: a string not shaped as
// one, a token the hub doesn't hold (never minted, or revoked), or one past
// its end. They answer alike, so a caller learns nothing about which.
var ErrRefused = errors.New("managementtoken: refused")

// ActorPrefix starts every management token's actor on the change record, so a
// rule can tell a management token's change from a person's.
const ActorPrefix = "manage:"

// The scopes a token is minted with (ADR-0067). Each opens its own
// tools, and a token's are fixed at mint.
const (
	// ScopeRead opens the reads: the loops, a loop's settings, the teams
	// and the connections.
	ScopeRead = "read"
	// ScopeRun opens pausing and resuming a loop.
	ScopeRun = "run"
	// ScopeConfigure opens creating a docker loop and a team, and editing a
	// docker loop and reading its mission.
	ScopeConfigure = "configure"
	// ScopeCredentials opens the tools that give a docker loop credentials:
	// its chat bot, secrets, and connections attached to it or its team.
	ScopeCredentials = "credentials"
)

// Scopes is every scope, in the order a token's are kept and listed in.
var Scopes = []string{ScopeRead, ScopeRun, ScopeConfigure, ScopeCredentials}

// ParseScopes is the scopes a mint names, each once and in Scopes' order.
// A mint that names none, or one Scopes doesn't hold, is refused.
func ParseScopes(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("name at least one scope: %s", strings.Join(Scopes, ", "))
	}
	for _, name := range names {
		if !slices.Contains(Scopes, name) {
			return nil, fmt.Errorf("no scope is named %q; the scopes are %s", name, strings.Join(Scopes, ", "))
		}
	}
	var scopes []string
	for _, scope := range Scopes {
		if slices.Contains(names, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

// Identity is who a token it takes speaks for, and what it may do.
type Identity struct {
	ID   string
	Name string
	// Scopes are the token's, nil for one minted before scopes.
	Scopes []string
	// OwnerUserID is the user who minted the token, "" for one the
	// operator token minted.
	OwnerUserID string
}

// MintedBeforeScopes reports whether the token was minted before scopes,
// so keeps the first three tools and gains no later one (ADR-0067).
func (identity Identity) MintedBeforeScopes() bool { return len(identity.Scopes) == 0 }

// Has reports whether the token was minted with scope.
func (identity Identity) Has(scope string) bool { return slices.Contains(identity.Scopes, scope) }

// Actor names the token on a loop's change record, by its name and its id,
// so a token minted later under a revoked one's name is told apart
// (ADR-0067).
func (identity Identity) Actor() string {
	return ActorPrefix + identity.Name + "#" + identity.ID
}

// Checker checks management tokens against the store's. The hub wires one and
// hands it to the management MCP.
type Checker struct {
	Tokens store.ManagementTokenStore
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Verify returns who token speaks for, or ErrRefused. A token it takes has
// its use recorded, at most once a minute: within the minute it writes
// nothing at all (Touch). Any other error is the store's.
func (checker *Checker) Verify(ctx context.Context, token string) (Identity, error) {
	if !store.IsManagementToken(token) {
		return Identity{}, ErrRefused
	}
	managementToken, err := checker.Tokens.GetByToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		return Identity{}, ErrRefused
	}
	if err != nil {
		return Identity{}, err
	}
	now := time.Now
	if checker.Now != nil {
		now = checker.Now
	}
	at := now().UnixMilli()
	if managementToken.ExpiresAt != 0 && at >= managementToken.ExpiresAt {
		return Identity{}, ErrRefused
	}
	// Most calls fall within the minute: they leave the write out, so a
	// valid token's calls don't each take the database's write lock.
	// Touch's own guard still holds when two calls race.
	if at-managementToken.LastUsedAt < store.ManagementTouchEvery {
		return identityOf(managementToken), nil
	}
	if err := checker.Tokens.Touch(ctx, managementToken.ID, at); err != nil {
		return Identity{}, err
	}
	return identityOf(managementToken), nil
}

func identityOf(managementToken *store.ManagementToken) Identity {
	return Identity{ID: managementToken.ID, Name: managementToken.Name, Scopes: managementToken.Scopes,
		OwnerUserID: managementToken.OwnerUserID}
}
