//go:build integration

package itest

import (
	"strconv"
	"strings"
	"testing"
)

// A loop whose owner user can't be reached is told who its owner is and
// why owner_dm can't reach them, in the refusal's own words, never that
// it has no owner configured (ADR-0075, #1959).
func TestTheCatalogNamesAnOwnerItCannotReach(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha")
	srv := startTelegramServer(t, t.TempDir(), tg)
	ws := workspaceWithScript(t, "!sysprompt\n")
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha", "workspace_path": ws, "workspace_mode": "dir"})

	operator := user{ID: 9393, First: "Operator", Username: "operator"}
	srv.allowOwner(tg, "alpha", operator)
	srv.mustJSON("PUT", "/api/loops/alpha/owner", map[string]any{"user": "admin"}, nil)
	srv.mustJSON("POST", "/api/telegram/senders/"+strconv.FormatInt(operator.ID, 10)+"/block", nil, nil)

	first := waitPrompt(t, srv, "alpha", 0)
	prompt := waitPromptAfterRotation(t, srv, "alpha", first.SessionID)
	for _, want := range []string{
		"Your owner is admin, a user of this hub, but owner_dm can't reach them:",
		"your owner's Telegram account is blocked on this hub",
		"Until it can, ask in control_room.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the catalog of a loop whose owner's sender is blocked lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "You have no owner configured") {
		t.Fatalf("a loop with an owner it can't reach is told it has none:\n%s", prompt)
	}
}
